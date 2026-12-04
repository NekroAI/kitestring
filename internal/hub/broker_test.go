package hub

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/NekroAI/kitestring/internal/store"
)

// R-56：慢客户端缓冲满了丢消息时记下欠账，下一次写出时补发一次全量重拉，不会漏。
func TestBrokerOwesResyncAfterDrop(t *testing.T) {
	b := newBroker()
	s := &sub{ch: make(chan string, 1)}
	b.subs[s] = struct{}{}
	b.publishSession(store.Session{Key: "claude:a"})
	b.publishSession(store.Session{Key: "claude:b"}) // 缓冲已满，被丢掉
	if !s.owed {
		t.Fatal("丢消息后应记下欠账")
	}
	w := httptest.NewRecorder()
	msg := <-s.ch
	w.WriteString(msg)
	s.settle(w)
	out := w.Body.String()
	if !strings.Contains(out, `"key":"claude:a"`) || !strings.Contains(out, "event: changed") || !strings.Contains(out, "sessions,requirements") {
		t.Fatalf("应先写出缓冲里的消息，再补发全量重拉：%s", out)
	}
	if s.owed {
		t.Fatal("补发后欠账清零")
	}
	if b.Rev() != 2 {
		t.Fatalf("每条消息都占一个序号：%d", b.Rev())
	}
}

// pollOnce 直接调用长轮询处理函数，返回解析好的响应。
func pollOnce(t *testing.T, b *broker, query string) pollOut {
	t.Helper()
	w := httptest.NewRecorder()
	b.servePoll(w, httptest.NewRequest("GET", "/api/stream/poll?"+query, nil))
	if w.Code != 200 {
		t.Fatalf("长轮询 %d：%s", w.Code, w.Body.String())
	}
	var out pollOut
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.Now <= 0 || out.Boot != b.boot {
		t.Fatalf("响应应带服务端时间和启动标识：%+v", out)
	}
	return out
}

// R-556：长轮询握手立即返回当前游标；带游标时补发之后的全部消息，session 的 rev 与 SSE 里一致。
func TestBrokerPollReplay(t *testing.T) {
	b := newBroker()
	b.publish("requirements")
	hello := pollOnce(t, b, "")
	if !hello.Hello || hello.Rev != 1 || len(hello.Events) != 0 {
		t.Fatalf("握手应立即返回当前游标：%+v", hello)
	}
	b.publishSession(store.Session{Key: "claude:a"})
	b.publishLane(LanePush{})
	out := pollOnce(t, b, fmt.Sprintf("after=%d&boot=%s&wait=5", hello.Rev, b.boot))
	if len(out.Events) != 2 || out.Rev != 3 {
		t.Fatalf("应补发游标之后的两条：%+v", out)
	}
	if e := out.Events[0]; e.Rev != 2 || e.Event != "session" || !strings.Contains(e.Data, `"rev":2`) || !strings.Contains(e.Data, `"key":"claude:a"`) {
		t.Fatalf("session 消息不对：%+v", e)
	}
	if e := out.Events[1]; e.Rev != 3 || e.Event != "lane" {
		t.Fatalf("lane 消息不对：%+v", e)
	}
	// 游标已是最新、wait=0：立即返回空列表
	if out := pollOnce(t, b, fmt.Sprintf("after=3&boot=%s&wait=0", b.boot)); len(out.Events) != 0 || out.Rev != 3 {
		t.Fatalf("没有新消息应返回空列表：%+v", out)
	}
}

// R-556：游标早于留存范围、Hub 重启过（boot 不同或游标比当前还新）时，返回一次全量重拉。
func TestBrokerPollResync(t *testing.T) {
	b := newBroker()
	for range ringSize + 10 {
		b.publish("sessions")
	}
	resync := func(name, q string) {
		t.Helper()
		out := pollOnce(t, b, q)
		if len(out.Events) != 1 || out.Events[0].Event != "changed" || !strings.Contains(out.Events[0].Data, "resync,") || out.Rev != b.Rev() {
			t.Fatalf("%s 应返回全量重拉：%+v", name, out)
		}
	}
	resync("游标早于留存范围", fmt.Sprintf("after=5&boot=%s&wait=5", b.boot))
	resync("boot 不同", fmt.Sprintf("after=%d&boot=old&wait=5", b.Rev()))
	resync("游标比当前还新", fmt.Sprintf("after=%d&boot=%s&wait=5", b.Rev()+5, b.boot))
	// 留存范围最早的一条之前的游标仍能补发
	oldest := b.Rev() - ringSize
	out := pollOnce(t, b, fmt.Sprintf("after=%d&boot=%s&wait=5", oldest, b.boot))
	if len(out.Events) != ringSize || out.Events[0].Rev != oldest+1 || out.Events[0].Event != "changed" {
		t.Fatalf("留存范围内应全部补发：%d 条，首条 %+v", len(out.Events), out.Events[0])
	}
}

// R-556：没有新消息时阻塞，来了新消息立即返回；一直没有就到时返回空列表。
func TestBrokerPollWaits(t *testing.T) {
	b := newBroker()
	done := make(chan pollOut, 1)
	start := time.Now()
	go func() { done <- pollOnce(t, b, fmt.Sprintf("after=0&boot=%s&wait=10", b.boot)) }()
	time.Sleep(100 * time.Millisecond)
	select {
	case out := <-done:
		t.Fatalf("没有新消息时应等待：%+v", out)
	default:
	}
	b.publish("decisions")
	select {
	case out := <-done:
		if len(out.Events) != 1 || out.Events[0].Data != `"decisions"` || out.Rev != 1 {
			t.Fatalf("应返回新消息：%+v", out)
		}
		if time.Since(start) > 3*time.Second {
			t.Fatal("新消息到了应立即返回")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("新消息到了长轮询没返回")
	}

	start = time.Now()
	out := pollOnce(t, b, fmt.Sprintf("after=1&boot=%s&wait=1", b.boot))
	if len(out.Events) != 0 || out.Rev != 1 {
		t.Fatalf("到时应返回空列表：%+v", out)
	}
	if d := time.Since(start); d < 900*time.Millisecond || d > 3*time.Second {
		t.Fatalf("应等满 wait 再返回：%s", d)
	}
}
