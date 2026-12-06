package relay

import (
	"bufio"
	"encoding/json"
	"io"
	"os"
	"strings"
)

// CodexLogEvent 是从 codex exec --json 输出流中解析出的一条事件（R-639）。
type CodexLogEvent struct {
	Type     string // thread.started | turn.started | item.started | item.completed | turn.completed | turn.failed | error
	ThreadID string
	ItemID   string
	ItemType string // command_execution | agent_message | file_change | ...
	Command  string
	Text     string
	ErrorMsg string
}

// ReadCodexLogFrom 从 logPath 的 offset 字节处起读取所有完整 NDJSON 行，
// 返回解析出的事件和新的字节偏移（不消费末尾尚未换行的半行，重启续读不丢不重）。
func ReadCodexLogFrom(logPath string, offset int64) ([]CodexLogEvent, int64, error) {
	f, err := os.Open(logPath)
	if err != nil {
		return nil, offset, err
	}
	defer f.Close()

	if offset > 0 {
		if _, err := f.Seek(offset, io.SeekStart); err != nil {
			return nil, offset, err
		}
	}

	br := bufio.NewReaderSize(f, 64*1024)
	var events []CodexLogEvent
	cur := offset
	for {
		line, rerr := br.ReadBytes('\n')
		if len(line) > 0 && line[len(line)-1] == '\n' {
			cur += int64(len(line))
			if ev, ok := ParseCodexLogEvent(string(line)); ok {
				events = append(events, ev)
			}
		}
		if rerr != nil {
			if rerr == io.EOF {
				break
			}
			return events, cur, rerr
		}
	}
	return events, cur, nil
}

// ParseCodexLogEvent 解析单行 codex exec --json 输出。
func ParseCodexLogEvent(line string) (CodexLogEvent, bool) {
	line = strings.TrimSpace(line)
	if line == "" || line[0] != '{' {
		return CodexLogEvent{}, false
	}
	var raw struct {
		Type      string `json:"type"`
		ThreadID  string `json:"thread_id"`
		SessionID string `json:"session_id"`
		Message   string `json:"message"`
		Error     any    `json:"error"`
		Item      *struct {
			ID      string `json:"id"`
			Type    string `json:"type"`
			Command string `json:"command"`
			Text    string `json:"text"`
		} `json:"item"`
	}
	if json.Unmarshal([]byte(line), &raw) != nil || raw.Type == "" {
		return CodexLogEvent{}, false
	}
	ev := CodexLogEvent{
		Type:     raw.Type,
		ThreadID: strings.TrimSpace(raw.ThreadID),
	}
	if ev.ThreadID == "" {
		ev.ThreadID = strings.TrimSpace(raw.SessionID)
	}
	if raw.Item != nil {
		ev.ItemID = raw.Item.ID
		ev.ItemType = raw.Item.Type
		ev.Command = strings.TrimSpace(raw.Item.Command)
		ev.Text = strings.TrimSpace(raw.Item.Text)
	}
	if raw.Type == "error" || raw.Type == "turn.failed" {
		if m := strings.TrimSpace(raw.Message); m != "" {
			ev.ErrorMsg = m
		} else if s, ok := raw.Error.(string); ok {
			ev.ErrorMsg = strings.TrimSpace(s)
		} else if m2, ok := raw.Error.(map[string]any); ok {
			if s, ok := m2["message"].(string); ok {
				ev.ErrorMsg = strings.TrimSpace(s)
			}
		}
	}
	return ev, true
}
