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

// AgyDriver 是 Antigravity 的自动拉起驱动（R-426）：
// 读取 agy 终端 shell 已注入的环境变量 ANTIGRAVITY_LS_ADDRESS、ANTIGRAVITY_CSRF_TOKEN、ANTIGRAVITY_PROJECT_ID，
// 调用本地 Connect HTTP+JSON 接口 POST http://$ANTIGRAVITY_LS_ADDRESS/product.v1.ConversationService/CreateConversation
// 创建继承工作区与精确模型 ID、带规范标题与接班首条 prompt 的新对话。无 LS 环境时优雅降级。
type AgyDriver struct {
	LSAddress     string
	CSRFToken     string
	ProjectID     string
	EnvironmentID string
	HTTPClient    *http.Client
	Getenv        func(string) string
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

	payload := map[string]any{
		"tags": []string{"kitestring-relay", req.HandoffCode},
	}
	if projectID != "" {
		payload["projectId"] = projectID
		if envID != "" {
			payload["environmentId"] = envID
		}
	}
	if title := strings.TrimSpace(req.Title); title != "" {
		payload["title"] = title
	}
	if model := sanitizeExactModel(req.Model); model != "" {
		payload["model"] = model
	}
	if prompt := strings.TrimSpace(req.Prompt); prompt != "" {
		payload["prompt"] = []map[string]string{{"text": prompt}}
	}

	raw, err := json.Marshal(payload)
	if err != nil {
		return SpawnResult{Supported: true, Tool: protocol.ToolAgy}, err
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, buildLSURL(addr, "CreateConversation"), bytes.NewReader(raw))
	if err != nil {
		return SpawnResult{Supported: true, Tool: protocol.ToolAgy}, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Connect-Protocol-Version", "1")
	httpReq.Header.Set("x-antigravity-csrf-token", csrf)

	resp, err := d.client().Do(httpReq)
	if err != nil {
		return SpawnResult{
			Supported:      false,
			Tool:           protocol.ToolAgy,
			DegradedReason: fmt.Sprintf("调用本地 Antigravity ConversationService 失败（%v），已降级为手动接力：请在新会话中运行 ks takeover --handoff %s", err, req.HandoffCode),
		}, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		msg := strings.TrimSpace(string(body))
		return SpawnResult{
			Supported:      false,
			Tool:           protocol.ToolAgy,
			DegradedReason: fmt.Sprintf("Antigravity CreateConversation 返回 HTTP %d（%s），已降级为手动接力：ks takeover --handoff %s", resp.StatusCode, msg, req.HandoffCode),
		}, fmt.Errorf("CreateConversation HTTP %d: %s", resp.StatusCode, msg)
	}

	var parsed struct {
		Conversation struct {
			ID          string `json:"id"`
			Annotations struct {
				Title string `json:"title"`
			} `json:"annotations"`
		} `json:"conversation"`
		ID string `json:"id"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return SpawnResult{Supported: true, Tool: protocol.ToolAgy}, fmt.Errorf("解析 CreateConversation 响应失败：%w", err)
	}
	cid := strings.TrimSpace(parsed.Conversation.ID)
	if cid == "" {
		cid = strings.TrimSpace(parsed.ID)
	}
	if cid == "" {
		return SpawnResult{Supported: true, Tool: protocol.ToolAgy}, fmt.Errorf("CreateConversation 响应缺少 conversation.id")
	}
	title := strings.TrimSpace(parsed.Conversation.Annotations.Title)
	if title == "" {
		title = strings.TrimSpace(req.Title)
	}
	return SpawnResult{
		Supported:      true,
		ConversationID: cid,
		Title:          title,
		Tool:           protocol.ToolAgy,
	}, nil
}

// ArchiveConversation 可选地通过 UpdateConversation 将旧会话标记为已归档。
func (d *AgyDriver) ArchiveConversation(ctx context.Context, conversationID string) error {
	addr, csrf, _, _ := d.resolveConfig()
	if addr == "" || csrf == "" || strings.TrimSpace(conversationID) == "" {
		return nil
	}
	raw, _ := json.Marshal(map[string]any{
		"conversationId": strings.TrimSpace(conversationID),
		"annotations":    map[string]any{"archived": true},
	})
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, buildLSURL(addr, "UpdateConversation"), bytes.NewReader(raw))
	if err != nil {
		return err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Connect-Protocol-Version", "1")
	httpReq.Header.Set("x-antigravity-csrf-token", csrf)
	resp, err := d.client().Do(httpReq)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("UpdateConversation HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return nil
}
