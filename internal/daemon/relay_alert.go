package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/NekroAI/kitestring/internal/protocol"
)

// 上下文分级提醒（R-426）：
// 根据 Hub 下发的按 Harness 3 档阈值（预警线 / 建议线 / 上限线）与 usageScanner / Stop 实测上下文，
// 在 hook 链路按级去重提醒（永不强杀正在执行的任务或测试）；低于预警线不提醒；压缩回落到预警线以下后自动重置档位。

func toolFromKey(key string) string {
	if i := strings.IndexByte(key, ':'); i > 0 {
		return key[:i]
	}
	return ""
}

// contextPolicyFor 返回 tool 生效的上下文分级阈值策略；未收到 Hub 配置时使用内置默认值。
func (d *Daemon) contextPolicyFor(tool string) protocol.ContextRelayPolicy {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.contextPolicyForLocked(tool)
}

func (d *Daemon) contextPolicyForLocked(tool string) protocol.ContextRelayPolicy {
	if d.devCfg.ContextRelay != nil {
		if p, ok := d.devCfg.ContextRelay[tool]; ok {
			return p
		}
	}
	return protocol.DefaultContextRelayPolicy(tool)
}

// noteContext 记录会话最新的实测上下文，并在上下文回落到预警线以下时（例如压缩后）重置已提醒档位。
func (d *Daemon) noteContext(sc protocol.SessionContext) {
	if sc.Key == "" || sc.Used <= 0 {
		return
	}
	tool := toolFromKey(sc.Key)
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.liveCtx == nil {
		d.liveCtx = map[string]protocol.SessionContext{}
	}
	if d.ctxRelayTier == nil {
		d.ctxRelayTier = map[string]int{}
	}
	prev := d.liveCtx[sc.Key]
	if sc.Model == "" {
		sc.Model = prev.Model
	}
	if sc.Max == 0 {
		sc.Max = prev.Max
	}
	d.liveCtx[sc.Key] = sc
	p := d.contextPolicyForLocked(tool)
	if protocol.ContextTier(sc.Used, p) == 0 {
		delete(d.ctxRelayTier, sc.Key)
	}
}

func (d *Daemon) relayExemptActiveLocked(key string, now time.Time) bool {
	until, ok := d.relayExempt[key]
	return ok && until.After(now)
}

// contextRelayReminder 计算本次 hook 是否需要附带上下文分级提醒（按级去重，永不强杀任务）。
// 长任务豁免期间（R-437 / D-5932）不发任何换班催促，仅保留工具自身自动压缩。
func (d *Daemon) contextRelayReminder(key, tool string) string {
	if key == "" {
		return ""
	}
	if tool == "" {
		tool = toolFromKey(key)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.relayExemptActiveLocked(key, time.Now()) {
		return ""
	}
	sc, ok := d.liveCtx[key]
	if !ok || sc.Used <= 0 {
		return ""
	}
	p := d.contextPolicyForLocked(tool)
	tier := protocol.ContextTier(sc.Used, p)
	if tier == 0 {
		delete(d.ctxRelayTier, key)
		return ""
	}
	if d.ctxRelayTier == nil {
		d.ctxRelayTier = map[string]int{}
	}
	if tier <= d.ctxRelayTier[key] {
		return ""
	}
	d.ctxRelayTier[key] = tier
	return formatContextRelayReminder(tool, tier, sc.Used, p)
}

func formatTokenCompact(n int) string {
	if n >= 10_000 {
		if n%10_000 == 0 {
			return fmt.Sprintf("%d 万", n/10_000)
		}
		return fmt.Sprintf("%.1f 万", float64(n)/10_000)
	}
	if n >= 1_000 {
		return fmt.Sprintf("%.1fk", float64(n)/1_000)
	}
	return fmt.Sprintf("%d", n)
}

func formatContextRelayReminder(tool string, tier, used int, p protocol.ContextRelayPolicy) string {
	how := "调用 ks relay --doing \"…\" --agreements \"…\" --caveats \"…\" 生成定向交接单（H-x）"
	if protocol.ContextRelayAutoSpawn(tool) {
		how = "调用 ks relay --doing \"…\" --agreements \"…\" --caveats \"…\" 自动拉起新会话接力（旧会话保持在线待接棒确认后安全退场）"
	}
	switch tier {
	case 1:
		return fmt.Sprintf("[Kitestring] 上下文预警（当前实测约 %s token，已达预警线 %s；建议线 %s / 上限线 %s）：不必打断当前任务，但在完成本段自然里程碑后即可准备换班，避免此时新开大型多步任务。需要换班时%s。\n",
			formatTokenCompact(used), formatTokenCompact(p.Warn), formatTokenCompact(p.Advise), formatTokenCompact(p.Limit), how)
	case 2:
		return fmt.Sprintf("[Kitestring] 上下文换班建议（当前实测约 %s token，已达建议线 %s；上限线 %s）：请把手头这一小步做稳结束，不再承接新任务，尽快%s。切勿强行中断正在执行的测试或构建，等当前步骤稳妥后再交班。\n",
			formatTokenCompact(used), formatTokenCompact(p.Advise), formatTokenCompact(p.Limit), how)
	case 3:
		return fmt.Sprintf("[Kitestring] 上下文达上限强提示（当前实测约 %s token，已达上限线 %s）：请立即停止开启新动作，在当前稳妥检查点马上%s（不会强杀正在运行的工具或测试，请等当前命令结束后立刻交班）。\n",
			formatTokenCompact(used), formatTokenCompact(p.Limit), how)
	default:
		return ""
	}
}

// hookAcceptsRelayReminder 判断当前 hook 事件是否适合附带分级上下文提醒。
func hookAcceptsRelayReminder(tool, rawEvent, mappedEvent string) bool {
	if tool == protocol.ToolAgy {
		return agyHookAcceptsContext(rawEvent)
	}
	switch mappedEvent {
	case "UserPromptSubmit", "PostToolUse":
		return true
	}
	return false
}

// syncContextToHub 通过 Hub 同步接口确认写入会话实测上下文，消除刚跨过预警线立即执行 ks relay 时的异步 WS 竞态（R-427）。
func (d *Daemon) syncContextToHub(ctx context.Context, sc protocol.SessionContext) error {
	if strings.TrimSpace(d.cfg.HubURL) == "" || sc.Key == "" || sc.Used <= 0 {
		return fmt.Errorf("missing hub url or context")
	}
	syncCtx, cancel := context.WithTimeout(ctx, 2500*time.Millisecond)
	defer cancel()
	var resp struct {
		OK bool `json:"ok"`
	}
	return d.hubJSON(syncCtx, "/api/device/context", sc, &resp)
}

// handleContextSync 供本机 ks relay 在发起换班前触发一次立即扫描并同步确认写入最新实测上下文与模型到 Hub（R-426、R-427）。
func (d *Daemon) handleContextSync(w http.ResponseWriter, r *http.Request) {
	key := strings.TrimSpace(r.URL.Query().Get("session"))
	var transcript string
	if key != "" {
		d.mu.Lock()
		if info := d.sessions[key]; info != nil {
			transcript = info.transcript
		}
		d.mu.Unlock()
	}
	if d.usage != nil {
		if key != "" && transcript != "" {
			d.usage.track(key, transcript)
		}
		d.usage.scan()
	}
	var out struct {
		SessionKey string `json:"session_key"`
		Used       int    `json:"used"`
		Max        int    `json:"max,omitempty"`
		Model      string `json:"model,omitempty"`
		Transcript string `json:"transcript,omitempty"`
		Synced     bool   `json:"synced"`
	}
	out.SessionKey = key
	if key != "" {
		d.mu.Lock()
		if sc, ok := d.liveCtx[key]; ok {
			out.Used, out.Max, out.Model = sc.Used, sc.Max, sc.Model
		}
		if info := d.sessions[key]; info != nil {
			out.Transcript = info.transcript
			if out.Model == "" {
				out.Model = info.model
			}
		}
		d.mu.Unlock()
		if d.usage != nil {
			if sc, ok := d.usage.contextFor(key); ok {
				if out.Used == 0 && sc.Used > 0 {
					out.Used = sc.Used
				}
				if out.Max == 0 && sc.Max > 0 {
					out.Max = sc.Max
				}
				if out.Model == "" {
					out.Model = sc.Model
				}
			}
		}
		if out.Used == 0 && out.Transcript != "" {
			used, maxCtx := contextUsage(out.Transcript)
			if used > 0 {
				out.Used, out.Max = used, maxCtx
				sc := protocol.SessionContext{Key: key, Used: used, Max: maxCtx, Model: out.Model}
				if d.usage != nil {
					d.usage.noteContext(sc)
				} else {
					d.noteContext(sc)
				}
			}
		}
		if out.Used > 0 {
			sc := protocol.SessionContext{Key: key, Used: out.Used, Max: out.Max, Model: out.Model}
			if err := d.syncContextToHub(r.Context(), sc); err == nil {
				out.Synced = true
				if d.usage != nil {
					d.usage.markContextSynced(sc)
				}
			} else if d.usage != nil {
				// 同步接口失败时放回 WS 通道保留重试兜底
				d.usage.noteContext(sc)
			}
		}
	}
	if d.usage != nil {
		d.sendUsage()
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(out)
}

// handleRelayStandby 记录无身份会话刚完成无新任务的 --fresh 接棒，首轮结束未挂 ks wait 时给一次轻量提示（R-437）。
func (d *Daemon) handleRelayStandby(w http.ResponseWriter, r *http.Request) {
	key := strings.TrimSpace(r.URL.Query().Get("session"))
	if key != "" {
		d.mu.Lock()
		if d.freshStandby == nil {
			d.freshStandby = map[string]bool{}
		}
		d.freshStandby[key] = true
		d.mu.Unlock()
	}
	w.WriteHeader(http.StatusNoContent)
}
