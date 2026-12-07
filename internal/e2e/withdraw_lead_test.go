package e2e

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/NekroAI/kitestring/internal/client"
	"github.com/NekroAI/kitestring/internal/store"
)

// R-671：主调度、主助理能撤回本项目任一会话提的待答决策（含已结束会话提的），必须写理由；
// 其他身份只能撤回自己提的，跨项目被拒；撤回别人提的，原会话还在就告知，已结束不通知，撤回自己提的不通知。
func TestWithdrawDecisionByLead(t *testing.T) {
	e := setup(t)
	cwd, _ := os.Getwd()
	c := client.New(10 * time.Second)
	ctx := context.Background()
	keys := []string{"wl-pm", "wl-aide", "wl-dev", "wl-old", "wl-far"}
	for _, sid := range keys {
		hook(t, "claude", map[string]any{"session_id": sid, "cwd": cwd, "hook_event_name": "UserPromptSubmit", "prompt": "上线", "prompt_id": "p0"})
	}
	e.waitFor("会话入库", func() bool { return e.session("claude:wl-far").ProjectID != "" })
	db := e.store.DB()
	if _, err := db.Exec(`INSERT INTO projects(id, name, created_at) VALUES('p-far', '远方项目', '2026-01-01T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE sessions SET project_id = 'p-far' WHERE key = 'claude:wl-far'`); err != nil {
		t.Fatal(err)
	}
	for _, kr := range [][2]string{{"claude:wl-pm", "pm"}, {"claude:wl-aide", "aide"}, {"claude:wl-dev", "dev"}, {"claude:wl-old", "dev"}, {"claude:wl-far", "aide"}} {
		if err := c.Do(ctx, "POST", "/agent/sessions/role", map[string]any{"session_key": kr[0], "role": kr[1]}, nil); err != nil {
			t.Fatal(err)
		}
	}
	raise := func(key, q string) store.Decision {
		var d store.Decision
		if err := c.Do(ctx, "POST", "/agent/decisions", map[string]any{"question": q, "options": []string{"甲", "乙"}, "session_key": key}, &d); err != nil {
			t.Fatal(err)
		}
		return d
	}
	withdraw := func(ref, key, reason, replacedBy string) (store.Decision, error) {
		var d store.Decision
		err := c.Do(ctx, "POST", "/agent/decisions/"+ref+"/withdraw", map[string]any{"session_key": key, "reason": reason, "replaced_by": replacedBy}, &d)
		return d, err
	}
	mustErr := func(err error, want string) {
		t.Helper()
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("应被拒绝并说明「%s」：%v", want, err)
		}
	}
	tells := func(key string) []string {
		rows, err := db.Query(`SELECT answer FROM decisions WHERE kind = ? AND session_key = ?`, store.KindTell, key)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var out []string
		for rows.Next() {
			var a string
			_ = rows.Scan(&a)
			if strings.Contains(a, "撤回了你提的决策") { // 排除身份变动等其他告知
				out = append(out, a)
			}
		}
		return out
	}

	byDev := raise("claude:wl-dev", "开发提的方案？")
	byOld := raise("claude:wl-old", "已结束会话提的方案？")
	byAide := raise("claude:wl-aide", "主助理自己提的？")
	repl := raise("claude:wl-aide", "替代它的新方案？")

	// 原提出的会话（wl-old）随后结束
	hook(t, "claude", map[string]any{"session_id": "wl-old", "cwd": cwd, "hook_event_name": "SessionEnd"})
	e.waitFor("会话结束", func() bool { return e.session("claude:wl-old").State == store.StateEnded })

	// 其他身份撤回别人提的：拒绝；跨项目的主调度也拒绝；没写理由拒绝（自己的也要写）
	_, err := withdraw(byDev.Code, "claude:wl-old", "想撤", "")
	mustErr(err, "只有主调度、主助理能撤回别的会话提的决策")
	_, err = withdraw(byDev.Code, "claude:wl-far", "跨项目", "")
	mustErr(err, "不属于你所在的项目")
	_, err = withdraw(byDev.Code, "claude:wl-pm", "  ", "")
	mustErr(err, "必须写明理由")
	_, err = withdraw(byDev.Code, "claude:wl-pm", "", "")
	mustErr(err, "必须写明理由")
	_, err = withdraw(byAide.Code, "claude:wl-aide", "", "")
	mustErr(err, "必须写明理由")
	if len(tells("claude:wl-dev")) != 0 {
		t.Fatalf("被拒绝的撤回不应通知：%v", tells("claude:wl-dev"))
	}

	// 主调度撤回开发提的（开发还在）：记撤回人与理由、被谁取代，告知开发
	got, err := withdraw(byDev.Code, "claude:wl-pm", "方案已定，不用再问", repl.Code)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != store.DecClosed || got.CloseReason != "方案已定，不用再问" || got.ReplacedBy != repl.Code || !strings.HasPrefix(got.ClosedBy, "主调度") {
		t.Fatalf("撤回后应已关闭并记下理由、取代和撤回人：%+v", got)
	}
	ts := tells("claude:wl-dev")
	if len(ts) != 1 || !strings.Contains(ts[0], byDev.Code) || !strings.Contains(ts[0], "方案已定，不用再问") || !strings.Contains(ts[0], repl.Code) {
		t.Fatalf("原会话还在应收到告知：%v", ts)
	}

	// 主助理撤回上一任（已结束会话）提的：不通知
	got, err = withdraw(byOld.Code, "claude:wl-aide", "上一任遗留，已不需要", "")
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != store.DecClosed || !strings.HasPrefix(got.ClosedBy, "主助理") {
		t.Fatalf("主助理应能撤回已结束会话提的：%+v", got)
	}
	if len(tells("claude:wl-old")) != 0 {
		t.Fatalf("会话已结束不应通知：%v", tells("claude:wl-old"))
	}

	// 撤回自己提的：不通知自己
	if _, err := withdraw(byAide.Code, "claude:wl-aide", "提错了", ""); err != nil {
		t.Fatal(err)
	}
	if len(tells("claude:wl-aide")) != 0 {
		t.Fatalf("撤回自己提的不应通知：%v", tells("claude:wl-aide"))
	}
}
