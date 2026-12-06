package hub

import (
	"bytes"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/roles"
	"github.com/NekroAI/kitestring/internal/store"
)

func TestToolPermission_OwnerApproveRejectAndAccessControl(t *testing.T) {
	e := newR627Env(t)
	ctx := e.ctx

	dc, outCh := attachTestConn(e, e.dev, protocol.CapAutoSession, protocol.CapManagedACP)

	pid, err := e.st.ResolveProject(ctx, e.dev.ID, "/Users/test/perm", &protocol.Git{Remote: "github.com/test/perm", Available: true})
	if err != nil {
		t.Fatal(err)
	}
	sessKey := "agy:conv-perm-1"
	if err := e.st.MarkSessionAutoStarted(ctx, sessKey, protocol.ToolAgy, "conv-perm-1", e.dev.ID, pid, "/Users/test/perm", roles.Dev); err != nil {
		t.Fatal(err)
	}

	// 主助理持有最高风险代答窗口，验证其绝不可代批 tool_permission（D-11072 #5）
	aideKey := "claude:aide-perm-1"
	if err := e.st.SaveSession(ctx, store.Session{
		Key: aideKey, Tool: protocol.ToolClaude, SessionID: "aide-perm-1",
		DeviceID: e.dev.ID, ProjectID: pid, State: store.StateIdle,
		StartedAt: time.Now(), LastActiveAt: time.Now(),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.SetRole(ctx, aideKey, roles.Aide); err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.CreateGrant(ctx, pid, aideKey, store.RiskMedium, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}

	// 1. 收到设备上报的越界授权请求
	req := protocol.PermRequest{
		PermID:     "perm-1",
		SessionKey: sessKey,
		ToolCallID: "call-1",
		ToolName:   "write_file",
		ToolKind:   "edit",
		Title:      "File /Users/miose/.outside.txt",
		Summary:    "/Users/miose/.outside.txt",
		Reason:     "write_file(/)",
		Mode:       "auto",
		Options: []protocol.PermOption{
			{OptionID: "allow", Name: "Allow", Kind: "allow_once"},
			{OptionID: "deny", Name: "Deny", Kind: "reject_once"},
		},
		RequestedAt: time.Now(),
	}
	e.h.handleDeviceMsg(ctx, dc, protocol.Envelope{Type: protocol.MsgPermRequest, PermRequest: &req})
	// 幂等重复上报不建第二张卡
	e.h.handleDeviceMsg(ctx, dc, protocol.Envelope{Type: protocol.MsgPermRequest, PermRequest: &req})

	list, err := e.st.PendingToolPerms(ctx, sessKey)
	if err != nil || len(list) != 1 {
		t.Fatalf("expected 1 pending tool_permission, got %d err=%v", len(list), err)
	}
	permDec := list[0]
	if permDec.RequestKind != store.RequestToolPermission || permDec.Hard != "permission" || permDec.PermMeta == nil || permDec.PermMeta.PermID != "perm-1" {
		t.Fatalf("unexpected tool_permission decision: %+v", permDec)
	}
	s, err := e.st.GetSession(ctx, sessKey)
	if err != nil || s.State != store.StateWaitApproval {
		t.Fatalf("expected session state waiting_approval, got %+v err=%v", s, err)
	}

	// 2. 访问控制（R-639 验收标准 2）：访客 / 分享 / 讨论 / 主助理一律不可批准
	guest := e.guest()
	answerPayload := map[string]any{
		"answers": []map[string]any{{"ref": permDec.Code, "answer": "批准", "verdict": "approved", "perm_option": "allow"}},
	}
	answerBody, _ := json.Marshal(answerPayload)

	// 2a. 未登录访客 → 401
	e.do(guest, http.MethodPost, "/api/decisions/answers", answerPayload, nil, http.StatusUnauthorized)

	// 2b. Origin: null 即使带所有者 cookie 也必须 401
	reqNull, _ := http.NewRequest(http.MethodPost, e.srv.URL+"/api/decisions/answers", bytes.NewReader(answerBody))
	reqNull.Header.Set("Content-Type", "application/json")
	reqNull.Header.Set("Origin", "null")
	respNull, err := e.owner.Do(reqNull)
	if err != nil {
		t.Fatal(err)
	}
	respNull.Body.Close()
	if respNull.StatusCode != http.StatusUnauthorized {
		t.Fatalf("Origin: null must get 401, got %d", respNull.StatusCode)
	}

	// 2c. 分享链接不可读取也不可批准授权请求
	sh := e.createShare(map[string]any{
		"name":  "guest-share",
		"links": []string{"访客"},
		"items": []map[string]any{{"kind": "req", "ref": e.ra.Code}},
	})
	tok := linkByName(sh, "访客").Token
	if tok == "" {
		t.Fatal("expected share token")
	}
	e.do(guest, http.MethodGet, "/api/share/"+tok+"/decisions/"+permDec.Code, nil, nil, http.StatusNotFound)
	e.do(guest, http.MethodPost, "/api/share/"+tok+"/decisions/"+permDec.Code, answerPayload, nil, http.StatusMethodNotAllowed)

	// 2d. 外部讨论接口不可批准授权请求
	respDisc, err := guest.Post(e.srv.URL+"/s/"+tok+"/decisions/"+permDec.Code+"/answer", "application/json", bytes.NewReader(answerBody))
	if err != nil {
		t.Fatal(err)
	}
	respDisc.Body.Close()
	if respDisc.StatusCode == http.StatusOK {
		t.Fatalf("discuss route must not approve tool_permission, got %d", respDisc.StatusCode)
	}

	// 2e. 主助理即使持有 high 授权窗口也必须 403 Forbidden
	e.do(e.agent, http.MethodPost, "/api/agent/decisions/"+permDec.Code+"/answer", map[string]any{
		"session_key": aideKey,
		"answer":      "批准",
		"verdict":     "approved",
		"reason":      "尝试代批",
		"risk":        "high",
		"hard_check":  "none",
	}, nil, http.StatusForbidden)

	// 3. 用户本人批准 → daemon 立即收到 MsgPermReply{Approved: true, OptionID: "allow"}
	e.do(e.owner, http.MethodPost, "/api/decisions/answers", answerPayload, nil, http.StatusOK)

	var gotReply *protocol.PermReply
	deadline := time.After(2 * time.Second)
	for gotReply == nil {
		select {
		case env := <-outCh:
			if env.Type == protocol.MsgPermReply && env.PermReply != nil {
				gotReply = env.PermReply
			}
		case <-deadline:
			t.Fatal("timed out waiting for MsgPermReply")
		}
	}
	if gotReply.PermID != "perm-1" || !gotReply.Approved || gotReply.OptionID != "allow" || gotReply.Reason != "user" {
		t.Fatalf("unexpected PermReply: %+v", gotReply)
	}

	// 会话状态恢复为 running，且 tool_permission 不进入普通文本注入队列
	s2, _ := e.st.GetSession(ctx, sessKey)
	if s2.State != store.StateRunning {
		t.Fatalf("expected session state restored to running, got %q", s2.State)
	}
	forDev, _ := e.st.DecisionsForDevice(ctx, e.dev.ID, time.Now().Add(-time.Hour))
	for _, d := range forDev {
		if d.RequestKind == store.RequestToolPermission {
			t.Fatalf("tool_permission must not enter text injection queue: %+v", d)
		}
	}
}

func TestToolPermission_TimeoutAutoRejectAndCancelTurn(t *testing.T) {
	orig := requestUnit
	SetRequestUnit(5 * time.Millisecond)
	defer SetRequestUnit(orig)

	e := newR627Env(t)
	ctx := e.ctx
	dc, outCh := attachTestConn(e, e.dev, protocol.CapAutoSession, protocol.CapManagedACP)

	pid, err := e.st.ResolveProject(ctx, e.dev.ID, "/Users/test/to", &protocol.Git{Remote: "github.com/test/to", Available: true})
	if err != nil {
		t.Fatal(err)
	}
	sessKey := "agy:conv-perm-to"
	_ = e.st.MarkSessionAutoStarted(ctx, sessKey, protocol.ToolAgy, "conv-perm-to", e.dev.ID, pid, "/Users/test/to", roles.Dev)

	e.h.handleDeviceMsg(ctx, dc, protocol.Envelope{
		Type: protocol.MsgPermRequest,
		PermRequest: &protocol.PermRequest{
			PermID:      "perm-to-1",
			SessionKey:  sessKey,
			ToolName:    "run_command",
			ToolKind:    "execute",
			Summary:     "curl -I https://example.com",
			Options:     []protocol.PermOption{{OptionID: "allow", Kind: "allow_once"}, {OptionID: "deny", Kind: "reject_once"}},
			RequestedAt: time.Now(),
		},
	})

	// 等 15 * 5ms = 75ms 超时自动按拒绝回传 daemon
	deadline := time.After(3 * time.Second)
	var got *protocol.PermReply
	for got == nil {
		select {
		case env := <-outCh:
			if env.Type == protocol.MsgPermReply && env.PermReply != nil {
				got = env.PermReply
			}
		case <-deadline:
			t.Fatal("timed out waiting for auto-reject PermReply")
		}
	}
	if got.PermID != "perm-to-1" || got.Approved || got.OptionID != "deny" || got.Reason != "timeout" {
		t.Fatalf("expected timeout auto-reject PermReply, got %+v", got)
	}

	// 验证 POST /api/sessions/{key}/cancel 仅所有者可调用，且向 daemon 下发 MsgCancelTurn
	e.do(e.guest(), http.MethodPost, "/api/sessions/"+sessKey+"/cancel", nil, nil, http.StatusUnauthorized)
	e.do(e.owner, http.MethodPost, "/api/sessions/"+sessKey+"/cancel", nil, nil, http.StatusOK)

	gotCancel := false
	deadline2 := time.After(2 * time.Second)
	for !gotCancel {
		select {
		case env := <-outCh:
			if env.Type == protocol.MsgCancelTurn && env.CancelTurn != nil && env.CancelTurn.SessionKey == sessKey {
				gotCancel = true
			}
		case <-deadline2:
			t.Fatal("timed out waiting for MsgCancelTurn")
		}
	}
}
