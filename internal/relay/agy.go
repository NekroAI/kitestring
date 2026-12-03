package relay

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/NekroAI/kitestring/internal/protocol"
)

// AgyDriver 是 Antigravity 的自动拉起驱动（R-426 / R-428）：
// 读取 agy 终端 shell 已注入的环境变量 ANTIGRAVITY_LS_ADDRESS、ANTIGRAVITY_CSRF_TOKEN、ANTIGRAVITY_PROJECT_ID（缺失时通过
// GetConversation 从原会话 metadata 补齐 projectId / environmentId），调用本地 Connect HTTP+JSON 接口
// POST http://$ANTIGRAVITY_LS_ADDRESS/product.v1.ConversationService/CreateConversation
// 创建继承项目环境与精确模型 ID、带规范标题与接班首条 prompt 的新对话；
// 若 CreateConversation 响应未体现规范标题，再以 UpdateConversation 兜底重命名（失败降级不阻断主流程）。无 LS 环境时优雅降级。
type AgyDriver struct {
	LSAddress      string
	CSRFToken      string
	ProjectID      string
	EnvironmentID  string
	ConversationID string
	HTTPClient     *http.Client
	Getenv         func(string) string
}

type agyConversation struct {
	ID       string `json:"id"`
	Metadata struct {
		ProjectID     string `json:"projectId"`
		EnvironmentID string `json:"environmentId"`
	} `json:"metadata"`
	Annotations struct {
		Title               string `json:"title"`
		ConversationGroupID string `json:"conversationGroupId"`
	} `json:"annotations"`
}

func (d *AgyDriver) Tool() string            { return protocol.ToolAgy }
func (d *AgyDriver) SupportsAutoSpawn() bool { return true }

func (d *AgyDriver) env(key string) string {
	if d.Getenv != nil {
		return strings.TrimSpace(d.Getenv(key))
	}
	return strings.TrimSpace(os.Getenv(key))
}

func (d *AgyDriver) resolveConfig() (addr, csrf, projectID, envID string) {
	addr = strings.TrimSpace(d.LSAddress)
	if addr == "" {
		addr = d.env("ANTIGRAVITY_LS_ADDRESS")
	}
	csrf = strings.TrimSpace(d.CSRFToken)
	if csrf == "" {
		csrf = d.env("ANTIGRAVITY_CSRF_TOKEN")
	}
	projectID = strings.TrimSpace(d.ProjectID)
	if projectID == "" {
		projectID = d.env("ANTIGRAVITY_PROJECT_ID")
	}
	envID = strings.TrimSpace(d.EnvironmentID)
	if envID == "" {
		envID = d.env("ANTIGRAVITY_ENVIRONMENT_ID")
	}
	return addr, csrf, projectID, envID
}

func (d *AgyDriver) resolveCallerConvID(fromSession string) string {
	if cid := strings.TrimSpace(d.ConversationID); cid != "" {
		return cid
	}
	if cid := d.env("ANTIGRAVITY_CONVERSATION_ID"); cid != "" {
		return cid
	}
	fromSession = strings.TrimSpace(fromSession)
	if i := strings.IndexByte(fromSession, ':'); i >= 0 && i+1 < len(fromSession) {
		return strings.TrimSpace(fromSession[i+1:])
	}
	return ""
}

func (d *AgyDriver) client() *http.Client {
	if d.HTTPClient != nil {
		return d.HTTPClient
	}
	return &http.Client{Timeout: 15 * time.Second}
}

func buildLSURL(addr, method string) string {
	addr = strings.TrimRight(strings.TrimSpace(addr), "/")
	if !strings.HasPrefix(addr, "http://") && !strings.HasPrefix(addr, "https://") {
		addr = "http://" + addr
	}
	return addr + "/product.v1.ConversationService/" + method
}

func sanitizeExactModel(model string) string {
	model = strings.TrimSpace(model)
	if model == "" || model == "<synthetic>" || strings.EqualFold(model, "auto") {
		return ""
	}
	return model
}

func (d *AgyDriver) callLS(ctx context.Context, addr, csrf, method string, payload any) (int, []byte, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return 0, nil, err
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, buildLSURL(addr, method), bytes.NewReader(raw))
	if err != nil {
		return 0, nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Connect-Protocol-Version", "1")
	httpReq.Header.Set("x-antigravity-csrf-token", csrf)

	resp, err := d.client().Do(httpReq)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	return resp.StatusCode, body, nil
}

func parseAgyConversation(body []byte) (agyConversation, error) {
	var wrapped struct {
		Conversation agyConversation `json:"conversation"`
		agyConversation
	}
	if err := json.Unmarshal(body, &wrapped); err != nil {
		return agyConversation{}, err
	}
	if strings.TrimSpace(wrapped.Conversation.ID) != "" {
		return wrapped.Conversation, nil
	}
	return wrapped.agyConversation, nil
}

func (d *AgyDriver) getConversation(ctx context.Context, addr, csrf, convID string) (agyConversation, bool) {
	status, body, err := d.callLS(ctx, addr, csrf, "GetConversation", map[string]any{
		"conversationId": convID,
	})
	if err != nil || status < 200 || status >= 300 {
		return agyConversation{}, false
	}
	conv, err := parseAgyConversation(body)
	if err != nil {
		return agyConversation{}, false
	}
	return conv, true
}

func (d *AgyDriver) updateAnnotations(ctx context.Context, addr, csrf, convID string, annotations map[string]any) (agyConversation, error) {
	status, body, err := d.callLS(ctx, addr, csrf, "UpdateConversation", map[string]any{
		"conversationId": strings.TrimSpace(convID),
		"annotations":    annotations,
	})
	if err != nil {
		return agyConversation{}, err
	}
	if status < 200 || status >= 300 {
		return agyConversation{}, fmt.Errorf("UpdateConversation HTTP %d: %s", status, strings.TrimSpace(string(body)))
	}
	conv, _ := parseAgyConversation(body)
	return conv, nil
}

func oneLineClip(s string, maxRunes int) string {
	s = strings.TrimSpace(strings.Join(strings.Fields(s), " "))
	if maxRunes <= 0 {
		return s
	}
	r := []rune(s)
	if len(r) <= maxRunes {
		return s
	}
	return string(r[:maxRunes]) + "…"
}

const legacyStandbyClause = "；若当前无待立即执行的动作，按你的身份规则挂起 ks wait 待命"

// buildSpawnPrompt 组装投递给 Antigravity CreateConversation 的首条拉起提示词（R-469）：
// 当 req.Doing 非空且原提示词尚未覆盖 doing 里的需求编号与进度内容时，显式点名需求编号、引用 doing 并封住待命出口；
// 当 req.Doing 为空时保持原提示词不变（允许按原提示词待命）。
func buildSpawnPrompt(req SpawnRequest) string {
	prompt := strings.TrimSpace(req.Prompt)
	doing := strings.TrimSpace(req.Doing)
	if doing == "" {
		return prompt
	}
	doingBrief := oneLineClip(doing, 200)
	reqs := protocol.ReqCodesIn(doing)
	if prompt != "" && promptCoversDoing(prompt, doingBrief, reqs) {
		return prompt
	}
	// 兼容旧版 Hub 下发的提示词：doing 非空时剔除条件待命出口，避免与继续推进指引冲突。
	prompt = strings.ReplaceAll(prompt, legacyStandbyClause, "")
	var note string
	if len(reqs) > 0 {
		reqList := strings.Join(reqs, "、")
		note = fmt.Sprintf("【接棒后立即继续】交接单中有进行中需求 %s（doing：%s）。执行 ks takeover 后请立即在本轮继续推进 %s，先动手执行下一步动作，不要停在待命状态。", reqList, doingBrief, reqList)
	} else {
		note = fmt.Sprintf("【接棒后立即继续】交接单中有进行中事项（doing：%s）。执行 ks takeover 后请立即在本轮先继续推进上述事项，不要停在待命状态。", doingBrief)
	}
	if prompt == "" {
		return note
	}
	return prompt + "\n\n" + note
}

func promptCoversDoing(prompt, doingBrief string, reqs []string) bool {
	if strings.Contains(prompt, "若当前无待立即执行的动作") {
		return false
	}
	if !strings.Contains(prompt, doingBrief) {
		return false
	}
	for _, r := range reqs {
		if !strings.Contains(prompt, r) {
			return false
		}
	}
	return true
}

// Spawn 调用 Antigravity ConversationService/CreateConversation 自动拉起接班新会话。
func (d *AgyDriver) Spawn(ctx context.Context, req SpawnRequest) (SpawnResult, error) {
	addr, csrf, projectID, envID := d.resolveConfig()
	if addr == "" || csrf == "" {
		return SpawnResult{
			Supported:      false,
			Tool:           protocol.ToolAgy,
			DegradedReason: fmt.Sprintf("当前环境未检测到 Antigravity LS（缺少 ANTIGRAVITY_LS_ADDRESS 或 ANTIGRAVITY_CSRF_TOKEN），已降级为手动接力：请在新会话中运行 ks takeover --handoff %s", req.HandoffCode),
		}, nil
	}

	// 若未注入 ANTIGRAVITY_PROJECT_ID，尝试通过 GetConversation 从原会话 metadata 补齐 projectId / environmentId（失败降级不阻断）。
	callerGroupID := ""
	if projectID == "" {
		if callerID := d.resolveCallerConvID(req.FromSession); callerID != "" {
			if caller, ok := d.getConversation(ctx, addr, csrf, callerID); ok {
				if pid := strings.TrimSpace(caller.Metadata.ProjectID); pid != "" {
					projectID = pid
				}
				if envID == "" {
					envID = strings.TrimSpace(caller.Metadata.EnvironmentID)
				}
				callerGroupID = strings.TrimSpace(caller.Annotations.ConversationGroupID)
			}
		}
	}

	tags := []string{"kitestring-relay"}
	if code := strings.TrimSpace(req.HandoffCode); code != "" {
		tags = append(tags, code)
	}
	payload := map[string]any{
		"tags": tags,
	}
	if projectID != "" {
		payload["projectId"] = projectID
		if envID != "" {
			payload["environmentId"] = envID
		}
	}
	desiredTitle := strings.TrimSpace(req.Title)
	if desiredTitle != "" {
		payload["title"] = desiredTitle
	}
	if model := sanitizeExactModel(req.Model); model != "" {
		payload["model"] = model
	}
	if prompt := buildSpawnPrompt(req); prompt != "" {
		payload["prompt"] = []map[string]string{{"text": prompt}}
	}

	status, body, err := d.callLS(ctx, addr, csrf, "CreateConversation", payload)
	if err != nil {
		return SpawnResult{
			Supported:      false,
			Tool:           protocol.ToolAgy,
			DegradedReason: fmt.Sprintf("调用本地 Antigravity ConversationService 失败（%v），已降级为手动接力：请在新会话中运行 ks takeover --handoff %s", err, req.HandoffCode),
		}, err
	}
	if status < 200 || status >= 300 {
		msg := strings.TrimSpace(string(body))
		return SpawnResult{
			Supported:      false,
			Tool:           protocol.ToolAgy,
			DegradedReason: fmt.Sprintf("Antigravity CreateConversation 返回 HTTP %d（%s），已降级为手动接力：ks takeover --handoff %s", status, msg, req.HandoffCode),
		}, fmt.Errorf("CreateConversation HTTP %d: %s", status, msg)
	}

	conv, err := parseAgyConversation(body)
	if err != nil {
		return SpawnResult{Supported: true, Tool: protocol.ToolAgy}, fmt.Errorf("解析 CreateConversation 响应失败：%w", err)
	}
	cid := strings.TrimSpace(conv.ID)
	if cid == "" {
		return SpawnResult{Supported: true, Tool: protocol.ToolAgy}, fmt.Errorf("CreateConversation 响应缺少 conversation.id")
	}

	// 若 CreateConversation 响应未落入规范标题（或需继承原会话分组），补调一次 UpdateConversation（失败降级不阻断主流程）。
	title := strings.TrimSpace(conv.Annotations.Title)
	patch := map[string]any{}
	if desiredTitle != "" && title != desiredTitle {
		patch["title"] = desiredTitle
	}
	if callerGroupID != "" && strings.TrimSpace(conv.Annotations.ConversationGroupID) != callerGroupID {
		patch["conversationGroupId"] = callerGroupID
	}
	if len(patch) > 0 {
		if updated, uerr := d.updateAnnotations(ctx, addr, csrf, cid, patch); uerr == nil {
			if ut := strings.TrimSpace(updated.Annotations.Title); ut != "" {
				title = ut
			}
		}
	}
	if title == "" {
		title = desiredTitle
	}
	return SpawnResult{
		Supported:      true,
		ConversationID: cid,
		Title:          title,
		Tool:           protocol.ToolAgy,
	}, nil
}

// SetTitle 通过 UpdateConversation 设置会话标题（失败返回 error，由调用方决定是否降级）。
func (d *AgyDriver) SetTitle(ctx context.Context, conversationID, title string) error {
	addr, csrf, _, _ := d.resolveConfig()
	if addr == "" || csrf == "" || strings.TrimSpace(conversationID) == "" || strings.TrimSpace(title) == "" {
		return nil
	}
	_, err := d.updateAnnotations(ctx, addr, csrf, conversationID, map[string]any{"title": strings.TrimSpace(title)})
	return err
}

// ArchiveConversation 可选地通过 UpdateConversation 将旧会话标记为已归档。
func (d *AgyDriver) ArchiveConversation(ctx context.Context, conversationID string) error {
	addr, csrf, _, _ := d.resolveConfig()
	if addr == "" || csrf == "" || strings.TrimSpace(conversationID) == "" {
		return nil
	}
	_, err := d.updateAnnotations(ctx, addr, csrf, conversationID, map[string]any{"archived": true})
	return err
}
