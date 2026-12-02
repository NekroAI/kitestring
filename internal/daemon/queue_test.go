package daemon

import (
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/NekroAI/kitestring/internal/protocol"
)

func TestQueueSynchronousNormalAndPushDeliveries(t *testing.T) {
	q, err := openQueue(filepath.Join(t.TempDir(), "daemon.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer q.close()

	var syncMode int
	if err := q.db.QueryRow(`PRAGMA synchronous`).Scan(&syncMode); err != nil {
		t.Fatal(err)
	}
	// SQLite synchronous=NORMAL 对应数值 1（OFF=0, NORMAL=1, FULL=2, EXTRA=3）
	if syncMode != 1 {
		t.Fatalf("daemon.db 应启用 synchronous(NORMAL)=1，实际 %d", syncMode)
	}

	if err := q.pushDeliveries(nil); err != nil {
		t.Fatalf("空批量写入不应报错：%v", err)
	}

	now := time.Now().UTC().Truncate(time.Millisecond)
	batch := []protocol.Delivery{
		{DecisionID: "dec-1", SessionKey: "claude:s1", TurnID: "turn-1", Time: now},
		{DecisionID: "dec-2", SessionKey: "claude:s1", TurnID: "turn-1", Time: now},
		// 同决策重复入队应被幂等忽略，不报错也不产生重复记录
		{DecisionID: "dec-1", SessionKey: "claude:s1", TurnID: "turn-1", Time: now},
	}
	if err := q.pushDeliveries(batch); err != nil {
		t.Fatalf("pushDeliveries 失败：%v", err)
	}

	_, deliveries, err := q.pending(10)
	if err != nil {
		t.Fatal(err)
	}
	if len(deliveries) != 2 {
		t.Fatalf("outbox 应去重保留 2 条 delivery，实际 %d 条：%+v", len(deliveries), deliveries)
	}
	for _, id := range []string{"dec-1", "dec-2"} {
		if !q.wasDelivered(id, "claude:s1") {
			t.Fatalf("%s 应记为已送达", id)
		}
	}
	if q.wasDelivered("dec-3", "claude:s1") {
		t.Fatal("未写入的 dec-3 不应记为已送达")
	}
}

func TestInjectionBatchDeliveryAndDecisionsSeq(t *testing.T) {
	d := newQDaemon(t, t.TempDir())
	d.toolCond = sync.NewCond(&d.mu)
	defer d.q.close()

	key := "claude:batch-s1"
	d.handleHubMsg(protocol.Envelope{
		Type: protocol.MsgDecisions,
		Decisions: []protocol.Decision{
			{ID: "d1", Kind: "tell", SessionKey: key, Answer: "第一条通知", Quiet: true},
			{ID: "d2", Kind: "tell", SessionKey: key, Answer: "第二条通知", Quiet: true},
			{ID: "d3", Kind: "tell", SessionKey: key, Answer: "第三条通知", Quiet: true},
		},
	})

	rec := httptest.NewRecorder()
	d.handleStatus(rec, httptest.NewRequest("GET", "/status", nil))
	var st map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &st); err != nil {
		t.Fatal(err)
	}
	if st["decisions_seq"] != float64(1) {
		t.Fatalf("收到一次 MsgDecisions 后 decisions_seq 应为 1，实际 %v", st["decisions_seq"])
	}

	ev := protocol.Event{Name: "UserPromptSubmit", Tool: "claude", SessionID: "batch-s1", TurnID: "t1"}
	text := d.injection(ev)
	for _, want := range []string{"第一条通知", "第二条通知", "第三条通知"} {
		if !strings.Contains(text, want) {
			t.Fatalf("批量注入应包含 %q：%s", want, text)
		}
	}
	if d.q.size() != 3 {
		t.Fatalf("outbox 应一次性写入 3 条回执，实际 %d", d.q.size())
	}
	if again := d.injection(protocol.Event{Name: "UserPromptSubmit", Tool: "claude", SessionID: "batch-s1", TurnID: "t2"}); again != "" {
		t.Fatalf("已送达的批次不应重复注入：%s", again)
	}
}
