package daemon

import (
	"bytes"
	"encoding/json"
	"strings"
	"time"

	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/summary"
)

// 托管 agy 会话一轮进行中收到网页消息时（R-678）：agy 把消息并进这一轮，做完当前这一步就回答，然后接着干活。
// 时间线只在一轮结束时显示回复，这段中途的回答要单独从 agy 记录里取出来上报。

// agyMidAskTTL：记下的消息多久还没找到回答就不再找。
const agyMidAskTTL = 30 * time.Minute

type agyMidAsk struct {
	text string
	at   time.Time
}

// noteAgyMidAsk 记下一句一轮进行中发给托管 agy 会话的网页消息。
func (d *Daemon) noteAgyMidAsk(key, text string, at time.Time) {
	text = strings.TrimSpace(text)
	if key == "" || text == "" {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.agyMidAsks == nil {
		d.agyMidAsks = map[string][]agyMidAsk{}
	}
	d.agyMidAsks[key] = append(d.agyMidAsks[key], agyMidAsk{text: text, at: at})
}

// takeAgyMidRepliesLocked 在 agy 记录里找记下的消息的回答，找到的生成中途回答事件并不再找；过期的丢掉。
func (d *Daemon) takeAgyMidRepliesLocked(key, sid, transcriptPath string, now time.Time) []protocol.Event {
	asks := d.agyMidAsks[key]
	if len(asks) == 0 || transcriptPath == "" {
		return nil
	}
	data := readTailBytes(transcriptPath, 512<<10)
	var out []protocol.Event
	var keep []agyMidAsk
	for _, a := range asks {
		if reply, at, ok := findAgyMidReply(data, a.text); ok {
			if at.IsZero() {
				at = now
			}
			out = append(out, protocol.Event{
				ID:        eventID(),
				Time:      at.UTC(),
				Tool:      protocol.ToolAgy,
				Name:      protocol.EventMidReply,
				SessionID: sid,
				Prompt:    summary.Truncate(a.text, protocol.PromptMax),
				LastReply: summary.Truncate(reply, protocol.MidReplyMax),
			})
			continue
		}
		if now.Sub(a.at) < agyMidAskTTL {
			keep = append(keep, a)
		}
	}
	if len(keep) == 0 {
		delete(d.agyMidAsks, key)
	} else {
		d.agyMidAsks[key] = keep
	}
	return out
}

// findAgyMidReply 在 agy 记录（transcript.jsonl 尾部）里找内容是 ask 的那一步用户输入，
// 返回它之后、下一次用户输入之前第一段非空的模型回答及其时间。
func findAgyMidReply(data []byte, ask string) (string, time.Time, bool) {
	ask = strings.TrimSpace(ask)
	if len(data) == 0 || ask == "" {
		return "", time.Time{}, false
	}
	var steps []agyStep
	for _, line := range bytes.Split(data, []byte("\n")) {
		line = bytes.TrimSpace(line)
		if len(line) == 0 {
			continue
		}
		var s agyStep
		if json.Unmarshal(line, &s) == nil {
			steps = append(steps, s)
		}
	}
	// 从后往前找最近一次内容是这句话的用户输入
	user := -1
	for i := len(steps) - 1; i >= 0; i-- {
		s := steps[i]
		if (s.Source == "USER_EXPLICIT" || s.Type == "USER_INPUT") && agyUserText(s.Content) == ask {
			user = i
			break
		}
	}
	if user < 0 {
		return "", time.Time{}, false
	}
	for _, s := range steps[user+1:] {
		if s.Source == "USER_EXPLICIT" || s.Type == "USER_INPUT" {
			return "", time.Time{}, false
		}
		if s.Source == "MODEL" && s.Type == "PLANNER_RESPONSE" {
			if txt := strings.TrimSpace(s.Content); txt != "" {
				at, _ := time.Parse(time.RFC3339Nano, s.CreatedAt)
				return txt, at, true
			}
		}
	}
	return "", time.Time{}, false
}

// agyUserText 取 agy 用户输入里你写的那句话（去掉 <USER_REQUEST> 包装和附加信息）。
func agyUserText(content string) string {
	c := strings.TrimSpace(content)
	if i := strings.Index(c, "<USER_REQUEST>"); i >= 0 {
		c = c[i+len("<USER_REQUEST>"):]
		if j := strings.Index(c, "</USER_REQUEST>"); j >= 0 {
			c = c[:j]
		}
	}
	return strings.TrimSpace(c)
}
