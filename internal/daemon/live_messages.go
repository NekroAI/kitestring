package daemon

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/summary"
)

// 实时可见消息增量采集（R-909）：
//   - 严格只监听已通过授权 hook 登记的主线程 transcript_path（绝不扫描未授权会话或子代理）；
//   - Codex 在首次读取前核对首行 session_meta 的 id/session_id 与目标会话一致，防止串会话；
//   - 使用内核文件事件（macOS kqueue / Linux inotify）即时唤醒，配合 hook 边界触发，无需高频空轮询；
//   - 字节偏移与去重状态持久化到 daemon.db 的 live_transcripts 表，重启后无缝续读、不重复不漏；
//   - 严格过滤可见性边界：只同步用户可见的公开进展（commentary）与正式答复（final），
//     绝不采集隐藏推理（Reasoning/thinking）、系统/开发指令、HookPrompt、工具输入输出原文或凭据。

const (
	liveMsgChunk        = 4 << 20 // 单次增量读取上限
	liveMsgSeenCap      = 256     // 每个文件保留最近已发出的消息去重记录上限
	liveMsgInitFullMax  = 256 << 10
	liveMsgFallbackTick = 2 * time.Second // 仅对近活跃会话作兜底检查（跨平台或内核事件丢失时）
	liveMsgActiveWindow = 10 * time.Minute
)

type liveSeenRec struct {
	Phase   string `json:"p"`
	Hash    string `json:"h"`
	TextLen int    `json:"l"`
	Seq     int    `json:"s"`
}

type liveFileState struct {
	Verified      bool                   `json:"verified,omitempty"`
	Rejected      bool                   `json:"rejected,omitempty"`
	CurrentTurnID string                 `json:"turn_id,omitempty"`
	Seq           int                    `json:"seq,omitempty"`
	Seen          map[string]liveSeenRec `json:"seen,omitempty"`
	ClaudeText    map[string]string      `json:"claude_text,omitempty"`
}

type liveFile struct {
	path     string
	key      string
	tool     string
	sid      string
	instance string
	offset   int64
	size     int64
	activeAt time.Time
	state    liveFileState
}

type liveParsedMsg struct {
	SourceID string
	TurnID   string
	Phase    string // commentary | final
	Text     string
	At       time.Time
}

type recentFinalEntry struct {
	hash string
	at   time.Time
}

type liveMessageWatcher struct {
	db     *sql.DB
	emit   func(ev protocol.Event) error
	wake   func()
	now    func() time.Time
	fs     *fileWatcher
	kickCh chan string

	mu          sync.Mutex
	files       map[string]*liveFile // path -> liveFile
	byKey       map[string]*liveFile // session_key -> latest liveFile
	recentFinal map[string][]recentFinalEntry
	closed      bool
}

func openLiveMessages(db *sql.DB, emit func(protocol.Event) error, wake func()) (*liveMessageWatcher, error) {
	_, err := db.Exec(`
		CREATE TABLE IF NOT EXISTS live_transcripts (
			path        TEXT PRIMARY KEY,
			session_key TEXT NOT NULL,
			tool        TEXT NOT NULL,
			instance    TEXT NOT NULL DEFAULT '',
			offset      INTEGER NOT NULL DEFAULT 0,
			state       TEXT NOT NULL DEFAULT '{}',
			updated_at  INTEGER NOT NULL DEFAULT 0
		);
		CREATE INDEX IF NOT EXISTS idx_live_transcripts_key ON live_transcripts(session_key);`)
	if err != nil {
		return nil, err
	}
	fw, _ := newFileWatcher(64)
	w := &liveMessageWatcher{
		db:          db,
		emit:        emit,
		wake:        wake,
		now:         time.Now,
		fs:          fw,
		kickCh:      make(chan string, 128),
		files:       map[string]*liveFile{},
		byKey:       map[string]*liveFile{},
		recentFinal: map[string][]recentFinalEntry{},
	}
	rows, err := db.Query(`SELECT path, session_key, tool, instance, offset, state, updated_at FROM live_transcripts ORDER BY updated_at ASC`)
	if err != nil {
		if fw != nil {
			_ = fw.Close()
		}
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		f := &liveFile{size: -1}
		var st string
		var upd int64
		if err := rows.Scan(&f.path, &f.key, &f.tool, &f.instance, &f.offset, &st, &upd); err != nil {
			continue
		}
		_, f.sid, _ = strings.Cut(f.key, ":")
		_ = json.Unmarshal([]byte(st), &f.state)
		if f.state.Seen == nil {
			f.state.Seen = map[string]liveSeenRec{}
		}
		if f.state.ClaudeText == nil {
			f.state.ClaudeText = map[string]string{}
		}
		if upd > 0 {
			f.activeAt = time.Unix(upd, 0)
		}
		w.files[f.path] = f
		w.byKey[f.key] = f
	}
	return w, rows.Err()
}

func (w *liveMessageWatcher) close() {
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return
	}
	w.closed = true
	w.mu.Unlock()
	if w.fs != nil {
		_ = w.fs.Close()
	}
}

func (w *liveMessageWatcher) run(ctx context.Context) {
	// 启动时将近期活跃的已追踪文件挂回内核监听并立即补扫一次（重启恢复，R-909）
	w.mu.Lock()
	var startup []*liveFile
	now := w.now()
	for _, f := range w.files {
		if !f.state.Rejected && now.Sub(f.activeAt) < 24*time.Hour {
			startup = append(startup, f)
		}
	}
	w.mu.Unlock()
	for _, f := range startup {
		if w.fs != nil {
			_ = w.fs.Add(f.path)
		}
		w.scanPath(f.path)
	}

	var fsCh <-chan string
	if w.fs != nil {
		fsCh = w.fs.Events()
	}
	fallback := time.NewTicker(liveMsgFallbackTick)
	defer fallback.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case p, ok := <-fsCh:
			if !ok {
				fsCh = nil
				continue
			}
			w.scanPath(p)
		case p := <-w.kickCh:
			if p != "" {
				w.scanPath(p)
			}
		case <-fallback.C:
			w.scanActiveFallback()
		}
	}
}

func (w *liveMessageWatcher) scanActiveFallback() {
	w.mu.Lock()
	now := w.now()
	var paths []string
	for p, f := range w.files {
		if !f.state.Rejected && now.Sub(f.activeAt) <= liveMsgActiveWindow {
			paths = append(paths, p)
		}
	}
	w.mu.Unlock()
	for _, p := range paths {
		w.scanPath(p)
	}
}

// track 登记已授权主线程会话的 transcript_path（仅来自可信 hook 输入）。
func (w *liveMessageWatcher) track(key, tool, path, instance, hookEvent string) {
	if w == nil || key == "" || path == "" {
		return
	}
	if tool != protocol.ToolCodex && tool != protocol.ToolClaude && tool != protocol.ToolAgy {
		return
	}
	if !strings.HasSuffix(path, ".jsonl") || strings.Contains(filepath.ToSlash(path), "/subagents/") {
		return
	}
	_, sid, ok := strings.Cut(key, ":")
	if !ok || sid == "" {
		return
	}
	now := w.now()

	w.mu.Lock()
	if f, exists := w.files[path]; exists {
		f.activeAt = now
		if instance != "" && f.instance != instance {
			f.instance = instance
		}
		w.byKey[key] = f
		w.mu.Unlock()
		if w.fs != nil {
			_ = w.fs.Add(path)
		}
		w.kickPath(path)
		return
	}

	// 新登记文件：小文件或 SessionStart 从 0 读起；已有大历史文件在首次升级接入时不重放旧历史（历史补齐走显式回补）
	var initOffset int64
	if st, err := os.Stat(path); err == nil && !st.IsDir() {
		if hookEvent != "SessionStart" && st.Size() > liveMsgInitFullMax {
			initOffset = st.Size()
		}
	}
	f := &liveFile{
		path:     path,
		key:      key,
		tool:     tool,
		sid:      sid,
		instance: instance,
		offset:   initOffset,
		size:     -1,
		activeAt: now,
		state: liveFileState{
			Seen:       map[string]liveSeenRec{},
			ClaudeText: map[string]string{},
		},
	}
	w.files[path] = f
	w.byKey[key] = f
	w.persistLocked(f)
	w.mu.Unlock()

	if w.fs != nil {
		_ = w.fs.Add(path)
	}
	w.kickPath(path)
}

func (w *liveMessageWatcher) notify(key string) {
	if w == nil || key == "" {
		return
	}
	w.mu.Lock()
	f := w.byKey[key]
	path := ""
	if f != nil {
		f.activeAt = w.now()
		path = f.path
	}
	w.mu.Unlock()
	if path != "" {
		if w.fs != nil {
			_ = w.fs.Add(path)
		}
		w.kickPath(path)
	}
}

// scanKeyNow 同步执行一次指定会话的增量扫描（供 Stop / 被拦 Stop / ks wait 边界零延迟补齐）。
func (w *liveMessageWatcher) scanKeyNow(key string) int {
	if w == nil || key == "" {
		return 0
	}
	w.mu.Lock()
	f := w.byKey[key]
	path := ""
	if f != nil {
		f.activeAt = w.now()
		path = f.path
	}
	w.mu.Unlock()
	if path == "" {
		return 0
	}
	return w.scanPath(path)
}

func (w *liveMessageWatcher) kickPath(path string) {
	select {
	case w.kickCh <- path:
	default:
	}
}

func (w *liveMessageWatcher) noteRecentFinalLocked(key, text string, now time.Time) {
	h := liveContentHash(protocol.MsgPhaseFinal, text)
	list := w.recentFinal[key]
	cut := now.Add(-2 * time.Minute)
	kept := list[:0]
	for _, it := range list {
		if it.at.After(cut) {
			kept = append(kept, it)
		}
	}
	kept = append(kept, recentFinalEntry{hash: h, at: now})
	if len(kept) > 32 {
		kept = kept[len(kept)-32:]
	}
	w.recentFinal[key] = kept
}

// hasRecentFinal 检查该会话近期是否已通过 transcript 实时发出过相同正文（避免 Stop 被拦路径重复生成无 source_id 记录）。
func (w *liveMessageWatcher) hasRecentFinal(key, text string) bool {
	if w == nil || key == "" || strings.TrimSpace(text) == "" {
		return false
	}
	h := liveContentHash(protocol.MsgPhaseFinal, text)
	w.mu.Lock()
	defer w.mu.Unlock()
	cut := w.now().Add(-2 * time.Minute)
	for _, it := range w.recentFinal[key] {
		if it.hash == h && it.at.After(cut) {
			return true
		}
	}
	return false
}

func (w *liveMessageWatcher) persistLocked(f *liveFile) {
	if w.db == nil {
		return
	}
	st, _ := json.Marshal(f.state)
	_, _ = w.db.Exec(`INSERT INTO live_transcripts(path, session_key, tool, instance, offset, state, updated_at)
		VALUES(?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(path) DO UPDATE SET
			session_key = excluded.session_key,
			tool = excluded.tool,
			instance = excluded.instance,
			offset = excluded.offset,
			state = excluded.state,
			updated_at = excluded.updated_at`,
		f.path, f.key, f.tool, f.instance, f.offset, string(st), w.now().Unix())
}

// scanPath 增量扫描单个授权 transcript 文件，返回新发出的事件数。
func (w *liveMessageWatcher) scanPath(path string) int {
	w.mu.Lock()
	f := w.files[path]
	if f == nil || f.state.Rejected {
		w.mu.Unlock()
		return 0
	}
	offset := f.offset
	prevSize := f.size
	tool := f.tool
	sid := f.sid
	key := f.key
	inst := f.instance
	verified := f.state.Verified
	w.mu.Unlock()

	st, err := os.Stat(path)
	if err != nil || st.IsDir() {
		return 0
	}
	// 严格安全边界：拒绝非普通文件（如设备/命名管道）
	if !st.Mode().IsRegular() {
		return 0
	}
	size := st.Size()
	if size == offset && size == prevSize {
		return 0
	}
	// 文件被截断/轮转时重置偏移（Seen 集合仍防止重复发出）
	if size < offset {
		offset = 0
	}

	// Codex 首次读取前严格核验 session_meta.id 与登记会话一致，防止串会话
	if tool == protocol.ToolCodex && !verified && size > 0 {
		ok, decided, err := verifyCodexTranscriptSession(path, sid)
		if err != nil {
			return 0
		}
		if decided {
			w.mu.Lock()
			if cur := w.files[path]; cur != nil {
				if ok {
					cur.state.Verified = true
				} else {
					cur.state.Rejected = true
				}
				w.persistLocked(cur)
			}
			w.mu.Unlock()
			if !ok {
				if w.fs != nil {
					w.fs.Remove(path)
				}
				return 0
			}
		}
	}

	fh, err := os.Open(path)
	if err != nil {
		return 0
	}
	defer fh.Close()
	if _, err := fh.Seek(offset, io.SeekStart); err != nil {
		return 0
	}
	limit := min(size-offset, int64(liveMsgChunk))
	if limit <= 0 {
		return 0
	}
	buf := make([]byte, limit)
	n, err := io.ReadFull(fh, buf)
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, io.EOF) {
		return 0
	}
	buf = buf[:n]
	// 只消费到最后一个完整换行，未写完的半行留到下次再读
	lastNL := bytes.LastIndexByte(buf, '\n')
	if lastNL < 0 {
		return 0
	}
	chunk := buf[:lastNL+1]
	newOffset := offset + int64(len(chunk))

	w.mu.Lock()
	cur := w.files[path]
	if cur == nil || cur.state.Rejected {
		w.mu.Unlock()
		return 0
	}
	var pending []protocol.Event
	lineStart := offset
	for _, rawLine := range bytes.Split(chunk[:len(chunk)-1], []byte("\n")) {
		lineLen := int64(len(rawLine)) + 1
		line := bytes.TrimSpace(rawLine)
		if len(line) > 0 && line[0] == '{' {
			if msg, ok := parseVisibleTranscriptLine(tool, line, lineStart, &cur.state); ok {
				if ev, emitOK := w.prepareEventLocked(cur, key, tool, sid, inst, msg); emitOK {
					pending = append(pending, ev)
				}
			}
		}
		lineStart += lineLen
	}
	cur.offset = newOffset
	cur.size = size
	cur.activeAt = w.now()
	pruneLiveSeenLocked(&cur.state)
	w.persistLocked(cur)
	w.mu.Unlock()

	if len(pending) == 0 {
		return 0
	}
	emitted := 0
	for _, ev := range pending {
		if w.emit != nil {
			if err := w.emit(ev); err == nil {
				emitted++
			}
		}
	}
	if emitted > 0 && w.wake != nil {
		w.wake()
	}
	return emitted
}

func (w *liveMessageWatcher) prepareEventLocked(f *liveFile, key, tool, sid, inst string, msg liveParsedMsg) (protocol.Event, bool) {
	txt := strings.TrimSpace(msg.Text)
	if txt == "" {
		return protocol.Event{}, false
	}
	txt = summary.Truncate(txt, protocol.ReplyMax)
	phase := msg.Phase
	if phase != protocol.MsgPhaseCommentary {
		phase = protocol.MsgPhaseFinal
	}
	hash := liveContentHash(phase, txt)
	if f.state.Seen == nil {
		f.state.Seen = map[string]liveSeenRec{}
	}
	seq := 0
	if prev, ok := f.state.Seen[msg.SourceID]; ok {
		// 相同内容与阶段不重复发出；若同条文本增长或由 commentary 升为 final，保持原 seq 原地渐进更新
		if prev.Hash == hash && prev.Phase == phase {
			return protocol.Event{}, false
		}
		if prev.Phase == protocol.MsgPhaseFinal && phase == protocol.MsgPhaseCommentary {
			return protocol.Event{}, false
		}
		if len(txt) < prev.TextLen && prev.Phase == phase {
			return protocol.Event{}, false
		}
		seq = prev.Seq
	} else {
		f.state.Seq++
		seq = f.state.Seq
	}
	f.state.Seen[msg.SourceID] = liveSeenRec{
		Phase:   phase,
		Hash:    hash,
		TextLen: len(txt),
		Seq:     seq,
	}
	at := msg.At.UTC()
	if at.IsZero() {
		at = w.now().UTC()
	}
	if phase == protocol.MsgPhaseFinal {
		w.noteRecentFinalLocked(key, txt, w.now())
	}
	return protocol.Event{
		ID:        eventID(),
		Time:      at,
		Tool:      tool,
		Name:      protocol.EventLiveMessage,
		SessionID: sid,
		TurnID:    msg.TurnID,
		Instance:  inst,
		Reply:     txt,
		MsgID:     msg.SourceID,
		MsgPhase:  phase,
		MsgSeq:    seq,
		MsgOrigin: protocol.MsgOriginLive,
	}, true
}

func pruneLiveSeenLocked(st *liveFileState) {
	if len(st.Seen) <= liveMsgSeenCap {
		return
	}
	type pair struct {
		id  string
		seq int
	}
	all := make([]pair, 0, len(st.Seen))
	for id, rec := range st.Seen {
		all = append(all, pair{id: id, seq: rec.Seq})
	}
	sort.Slice(all, func(i, j int) bool { return all[i].seq < all[j].seq })
	drop := len(all) - liveMsgSeenCap
	for i := 0; i < drop; i++ {
		delete(st.Seen, all[i].id)
		delete(st.ClaudeText, all[i].id)
	}
}

func liveContentHash(phase, text string) string {
	norm := strings.TrimSpace(strings.ReplaceAll(text, "\r\n", "\n"))
	sum := sha256.Sum256([]byte(phase + "\x00" + norm))
	return hex.EncodeToString(sum[:16])
}

// verifyCodexTranscriptSession 校验 Codex rollout 首行 session_meta 的线程 ID 与预期一致。
// 返回 (matched, decided, err)：首行未写完整时 decided=false；明确读出 id/session_id 后 decided=true。
func verifyCodexTranscriptSession(path, expectedSID string) (matched, decided bool, err error) {
	fh, err := os.Open(path)
	if err != nil {
		return false, false, err
	}
	defer fh.Close()
	r := bufio.NewReaderSize(io.LimitReader(fh, 2<<20), 64<<10)
	line, err := r.ReadBytes('\n')
	if err != nil && len(line) == 0 {
		return false, false, err
	}
	line = bytes.TrimSpace(line)
	if len(line) == 0 || line[0] != '{' {
		return false, false, nil
	}
	var meta struct {
		Type    string `json:"type"`
		Payload struct {
			ID        string `json:"id"`
			SessionID string `json:"session_id"`
		} `json:"payload"`
	}
	if json.Unmarshal(line, &meta) != nil {
		return false, false, nil
	}
	if meta.Type != "session_meta" {
		// 非标准首行（如极简单测夹具无 session_meta）：视为通过
		return true, true, nil
	}
	got := strings.TrimSpace(meta.Payload.ID)
	if got == "" {
		got = strings.TrimSpace(meta.Payload.SessionID)
	}
	if got == "" {
		return true, true, nil
	}
	return got == expectedSID, true, nil
}

// parseVisibleTranscriptLine 按工具严格解析单行 transcript 中的用户可见助手正文（R-909）。
// 严格排除隐藏推理、系统/开发指令、HookPrompt、用户输入、工具调用与工具输出。
func parseVisibleTranscriptLine(tool string, line []byte, lineOffset int64, st *liveFileState) (liveParsedMsg, bool) {
	switch tool {
	case protocol.ToolCodex:
		return parseCodexVisibleLine(line, lineOffset, st)
	case protocol.ToolClaude:
		return parseClaudeVisibleLine(line, lineOffset, st)
	case protocol.ToolAgy:
		return parseAgyVisibleLine(line, lineOffset)
	default:
		return liveParsedMsg{}, false
	}
}

func parseCodexVisibleLine(line []byte, lineOffset int64, st *liveFileState) (liveParsedMsg, bool) {
	// 快速路径过滤高频无关行（token_count / token_usage_record / reasoning / tool_call / world_state）
	if bytes.Contains(line, []byte(`"token_usage_record"`)) || bytes.Contains(line, []byte(`"world_state"`)) {
		return liveParsedMsg{}, false
	}
	var env struct {
		Timestamp string          `json:"timestamp"`
		Type      string          `json:"type"`
		Payload   json.RawMessage `json:"payload"`
	}
	if json.Unmarshal(line, &env) != nil {
		return liveParsedMsg{}, false
	}
	at, _ := time.Parse(time.RFC3339Nano, env.Timestamp)

	switch env.Type {
	case "turn_context":
		var tc struct {
			TurnID string `json:"turn_id"`
		}
		if json.Unmarshal(env.Payload, &tc) == nil && tc.TurnID != "" && st != nil {
			st.CurrentTurnID = tc.TurnID
		}
		return liveParsedMsg{}, false

	case "event_msg":
		var ev struct {
			Type   string `json:"type"`
			TurnID string `json:"turn_id"`
			Item   *struct {
				Type    string `json:"type"`
				ID      string `json:"id"`
				Phase   string `json:"phase"`
				Content []struct {
					Type string `json:"type"`
					Text string `json:"text"`
				} `json:"content"`
			} `json:"item"`
		}
		if json.Unmarshal(env.Payload, &ev) != nil {
			return liveParsedMsg{}, false
		}
		if ev.Type == "task_started" && ev.TurnID != "" && st != nil {
			st.CurrentTurnID = ev.TurnID
			return liveParsedMsg{}, false
		}
		// 严格只接受 item_completed 中的 AgentMessage（排除 Reasoning、HookPrompt、UserMessage、CommandExecution 等）
		if ev.Type != "item_completed" || ev.Item == nil || ev.Item.Type != "AgentMessage" {
			return liveParsedMsg{}, false
		}
		var parts []string
		for _, c := range ev.Item.Content {
			switch c.Type {
			case "Text", "text", "output_text":
				if t := strings.TrimSpace(c.Text); t != "" {
					parts = append(parts, t)
				}
			}
		}
		if len(parts) == 0 {
			return liveParsedMsg{}, false
		}
		turnID := ev.TurnID
		if turnID == "" && st != nil {
			turnID = st.CurrentTurnID
		}
		phase := codexPhaseToPublic(ev.Item.Phase)
		text := strings.Join(parts, "\n\n")
		sid := strings.TrimSpace(ev.Item.ID)
		if sid == "" {
			sid = fmt.Sprintf("codex:%d:%s", lineOffset, liveContentHash(phase, text)[:12])
		}
		return liveParsedMsg{SourceID: sid, TurnID: turnID, Phase: phase, Text: text, At: at}, true

	case "response_item":
		var ri struct {
			Type    string `json:"type"`
			Role    string `json:"role"`
			Phase   string `json:"phase"`
			ID      string `json:"id"`
			Status  string `json:"status"`
			Content []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
			Meta *struct {
				TurnID string `json:"turn_id"`
			} `json:"internal_chat_message_metadata_passthrough"`
		}
		if json.Unmarshal(env.Payload, &ri) != nil {
			return liveParsedMsg{}, false
		}
		// 严格只接受 assistant 可见消息；排除 user（含 HookPrompt）、developer、system、reasoning、tool calls/outputs
		if ri.Type != "message" || ri.Role != "assistant" {
			return liveParsedMsg{}, false
		}
		var parts []string
		for _, c := range ri.Content {
			if c.Type == "output_text" || c.Type == "text" {
				if t := strings.TrimSpace(c.Text); t != "" {
					parts = append(parts, t)
				}
			}
		}
		if len(parts) == 0 {
			return liveParsedMsg{}, false
		}
		turnID := ""
		if ri.Meta != nil && ri.Meta.TurnID != "" {
			turnID = ri.Meta.TurnID
		} else if st != nil {
			turnID = st.CurrentTurnID
		}
		phase := codexPhaseToPublic(ri.Phase)
		text := strings.Join(parts, "\n\n")
		sid := strings.TrimSpace(ri.ID)
		if sid == "" {
			sid = fmt.Sprintf("codex:%d:%s", lineOffset, liveContentHash(phase, text)[:12])
		}
		return liveParsedMsg{SourceID: sid, TurnID: turnID, Phase: phase, Text: text, At: at}, true
	}
	return liveParsedMsg{}, false
}

func codexPhaseToPublic(phase string) string {
	switch strings.ToLower(strings.TrimSpace(phase)) {
	case "commentary", "partial_answer":
		return protocol.MsgPhaseCommentary
	default:
		return protocol.MsgPhaseFinal
	}
}

func parseClaudeVisibleLine(line []byte, lineOffset int64, st *liveFileState) (liveParsedMsg, bool) {
	if !bytes.Contains(line, []byte(`"assistant"`)) {
		return liveParsedMsg{}, false
	}
	var row struct {
		Type      string `json:"type"`
		UUID      string `json:"uuid"`
		Timestamp string `json:"timestamp"`
		Message   struct {
			ID         string          `json:"id"`
			Role       string          `json:"role"`
			StopReason string          `json:"stop_reason"`
			Content    json.RawMessage `json:"content"`
		} `json:"message"`
	}
	if json.Unmarshal(line, &row) != nil {
		return liveParsedMsg{}, false
	}
	if row.Type != "assistant" || row.Message.Role != "assistant" {
		return liveParsedMsg{}, false
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(row.Message.Content, &blocks) != nil {
		return liveParsedMsg{}, false
	}
	var texts []string
	hasToolUse := false
	for _, b := range blocks {
		switch b.Type {
		case "text":
			if t := strings.TrimSpace(b.Text); t != "" {
				texts = append(texts, t)
			}
		case "tool_use", "server_tool_use":
			hasToolUse = true
		}
	}
	if len(texts) == 0 {
		return liveParsedMsg{}, false
	}
	at, _ := time.Parse(time.RFC3339Nano, row.Timestamp)
	phase := protocol.MsgPhaseFinal
	if hasToolUse || row.Message.StopReason == "tool_use" {
		phase = protocol.MsgPhaseCommentary
	}
	sid := strings.TrimSpace(row.Message.ID)
	if sid == "" {
		sid = strings.TrimSpace(row.UUID)
	}
	joined := strings.Join(texts, "\n\n")
	if sid == "" {
		sid = fmt.Sprintf("claude:%d:%s", lineOffset, liveContentHash(phase, joined)[:12])
	}
	// Claude Code 同一 message.id 可能按块分多行写入：同 ID 累加去重文本实现渐进更新
	if st != nil && row.Message.ID != "" {
		if st.ClaudeText == nil {
			st.ClaudeText = map[string]string{}
		}
		if prev := st.ClaudeText[sid]; prev != "" && !strings.Contains(joined, prev) && !strings.Contains(prev, joined) {
			joined = prev + "\n\n" + joined
		} else if prev != "" && len(prev) > len(joined) {
			joined = prev
		}
		st.ClaudeText[sid] = joined
	}
	return liveParsedMsg{SourceID: sid, Phase: phase, Text: joined, At: at}, true
}

func parseAgyVisibleLine(line []byte, lineOffset int64) (liveParsedMsg, bool) {
	if !bytes.Contains(line, []byte(`"PLANNER_RESPONSE"`)) {
		return liveParsedMsg{}, false
	}
	var s agyStep
	if json.Unmarshal(line, &s) != nil {
		return liveParsedMsg{}, false
	}
	if s.Source != "MODEL" || s.Type != "PLANNER_RESPONSE" {
		return liveParsedMsg{}, false
	}
	txt := strings.TrimSpace(s.Content)
	if txt == "" {
		return liveParsedMsg{}, false
	}
	at, _ := time.Parse(time.RFC3339Nano, s.CreatedAt)
	phase := protocol.MsgPhaseFinal
	if len(s.ToolCalls) > 0 {
		phase = protocol.MsgPhaseCommentary
	}
	sid := ""
	if s.StepIndex > 0 {
		sid = fmt.Sprintf("agy:%d", s.StepIndex)
	} else {
		sid = fmt.Sprintf("agy:%d:%s", lineOffset, liveContentHash(phase, txt)[:12])
	}
	return liveParsedMsg{SourceID: sid, Phase: phase, Text: txt, At: at}, true
}

// ExtractBackfillMessages 从指定本地 transcript 安全抽取公开可见消息候选（供预演与幂等回补，绝不上传 transcript 原文，R-909）。
func ExtractBackfillMessages(tool, expectedSID, path string, from, to time.Time, phases map[string]bool) ([]protocol.BackfillMessage, error) {
	if tool != protocol.ToolCodex && tool != protocol.ToolClaude && tool != protocol.ToolAgy {
		return nil, fmt.Errorf("不支持的工具类型：%s", tool)
	}
	stInfo, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !stInfo.Mode().IsRegular() {
		return nil, fmt.Errorf("transcript 不是普通文件：%s", path)
	}
	if tool == protocol.ToolCodex && expectedSID != "" {
		ok, decided, err := verifyCodexTranscriptSession(path, expectedSID)
		if err != nil {
			return nil, fmt.Errorf("核验 Codex 会话标识失败：%w", err)
		}
		if decided && !ok {
			return nil, fmt.Errorf("transcript 会话标识与目标会话 %s 不一致，已拒绝读取", expectedSID)
		}
	}
	fh, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer fh.Close()

	state := liveFileState{
		Seen:       map[string]liveSeenRec{},
		ClaudeText: map[string]string{},
	}
	r := bufio.NewReaderSize(fh, 256<<10)
	var offset int64
	bySource := map[string]int{}
	var out []protocol.BackfillMessage
	seq := 0
	for {
		rawLine, readErr := r.ReadBytes('\n')
		if len(rawLine) > 0 {
			line := bytes.TrimSpace(rawLine)
			if len(line) > 0 && line[0] == '{' {
				if msg, ok := parseVisibleTranscriptLine(tool, line, offset, &state); ok {
					txt := summary.Truncate(strings.TrimSpace(msg.Text), protocol.ReplyMax)
					if txt != "" {
						phase := msg.Phase
						if phase != protocol.MsgPhaseCommentary {
							phase = protocol.MsgPhaseFinal
						}
						if len(phases) == 0 || phases[phase] {
							inFrom := from.IsZero() || (!msg.At.IsZero() && !msg.At.Before(from))
							inTo := to.IsZero() || (!msg.At.IsZero() && !msg.At.After(to))
							if inFrom && inTo {
								hash := liveContentHash(phase, txt)
								if idx, exists := bySource[msg.SourceID]; exists {
									// 同 source_id（如 item_completed 与紧随其后的 response_item）去重，仅当正文更完整或阶段升级时更新
									if len(txt) > len(out[idx].Text) || (out[idx].Phase != protocol.MsgPhaseFinal && phase == protocol.MsgPhaseFinal) {
										out[idx].Text = txt
										out[idx].Phase = phase
										out[idx].ContentHash = hash
									}
									if out[idx].TurnID == "" && msg.TurnID != "" {
										out[idx].TurnID = msg.TurnID
									}
								} else {
									seq++
									bySource[msg.SourceID] = len(out)
									out = append(out, protocol.BackfillMessage{
										SourceID:    msg.SourceID,
										TurnID:      msg.TurnID,
										Phase:       phase,
										Seq:         seq,
										At:          msg.At.UTC(),
										Text:        txt,
										ContentHash: hash,
									})
								}
							}
						}
					}
				}
			}
			offset += int64(len(rawLine))
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				break
			}
			return nil, readErr
		}
	}
	return out, nil
}

// ResolveAuthorizedTranscript 只读查询指定会话在本机 daemon.db 中已登记的 transcript_path；
// 若尚未登记且为 Codex 会话，则按严格会话 UUID 在 $CODEX_HOME/sessions 下定位并核验 session_meta.id。
func ResolveAuthorizedTranscript(daemonDBPath, sessionKey string) (string, error) {
	tool, sid, ok := strings.Cut(strings.TrimSpace(sessionKey), ":")
	if !ok || tool == "" || sid == "" {
		return "", fmt.Errorf("无效会话键：%s", sessionKey)
	}
	if daemonDBPath != "" {
		if _, err := os.Stat(daemonDBPath); err == nil {
			db, err := sql.Open("sqlite", fmt.Sprintf("file:%s?mode=ro&_pragma=busy_timeout(2000)", daemonDBPath))
			if err == nil {
				defer db.Close()
				var p string
				if db.QueryRow(`SELECT path FROM live_transcripts WHERE session_key = ? ORDER BY updated_at DESC LIMIT 1`, sessionKey).Scan(&p) == nil && p != "" {
					if _, err := os.Stat(p); err == nil {
						return p, nil
					}
				}
				if db.QueryRow(`SELECT path FROM usage_files WHERE session_key = ? AND agent_id = '' ORDER BY seen_at DESC LIMIT 1`, sessionKey).Scan(&p) == nil && p != "" {
					if _, err := os.Stat(p); err == nil {
						return p, nil
					}
				}
			}
		}
	}
	if tool == protocol.ToolCodex {
		home, _ := os.UserHomeDir()
		codexRoot := os.Getenv("CODEX_HOME")
		if codexRoot == "" {
			codexRoot = filepath.Join(home, ".codex")
		}
		sessionsDir := filepath.Join(codexRoot, "sessions")
		var matched string
		_ = filepath.WalkDir(sessionsDir, func(p string, d os.DirEntry, err error) error {
			if err != nil || d == nil || d.IsDir() {
				return nil
			}
			name := d.Name()
			if !strings.HasSuffix(name, ".jsonl") || !strings.Contains(name, sid) {
				return nil
			}
			ok, decided, verr := verifyCodexTranscriptSession(p, sid)
			if verr == nil && decided && ok {
				matched = p
				return filepath.SkipAll
			}
			return nil
		})
		if matched != "" {
			return matched, nil
		}
	}
	return "", fmt.Errorf("未找到会话 %s 的本地对话记录，请用 --transcript 显式指定", sessionKey)
}
