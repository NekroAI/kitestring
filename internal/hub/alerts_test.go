package hub

import (
	"bytes"
	"context"
	"encoding/json"
	"io/fs"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/NekroAI/kitestring/internal/notify"
	"github.com/NekroAI/kitestring/internal/roles"
	"github.com/NekroAI/kitestring/internal/store"
)

type recordedPush struct {
	Title string `json:"title"`
	Body  string `json:"body"`
	URL   string `json:"url"`
}

func setupBarkCapture(t *testing.T, h *Hub) *[]recordedPush {
	t.Helper()
	var mu sync.Mutex
	var got []recordedPush
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var p recordedPush
		_ = json.NewDecoder(r.Body).Decode(&p)
		mu.Lock()
		got = append(got, p)
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)

	ctx := context.Background()
	s, err := h.Settings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	s.PublicURL = "https://ks.example.com"
	s.NotifyDefault = store.NotifyConfig{
		Bark: &store.BarkConfig{Server: srv.URL, Key: "testkey"},
	}
	if err := h.SaveSettings(ctx, s); err != nil {
		t.Fatal(err)
	}
	return &got
}

func waitPushCount(t *testing.T, got *[]recordedPush, want int) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if len(*got) >= want {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("期望至少收到 %d 条推送，实际 %d 条：%#v", want, len(*got), *got)
}

func TestStorageAlertNotifyRecoverAndWakeWaiters(t *testing.T) {
	ext := filepath.Join(t.TempDir(), "ext")
	if err := os.Mkdir(ext, 0o700); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	denied := false
	fakeFilesStat(t, ext, func() (os.FileInfo, error) {
		mu.Lock()
		defer mu.Unlock()
		if denied {
			return nil, &fs.PathError{Op: "stat", Path: ext, Err: syscall.EPERM}
		}
		return os.Stat(ext)
	})

	st, err := store.Open(filepath.Join(t.TempDir(), "hub.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	h := New(st, slog.Default())
	h.ConfigureFilesDir(ext, "")
	pushes := setupBarkCapture(t, h)

	ctx := context.Background()
	tok := NewDeviceToken()
	dev, err := st.CreateDevice(ctx, "mac-mini", HashToken(tok))
	if err != nil {
		t.Fatal(err)
	}
	proj, err := st.ResolveProject(ctx, dev.ID, "/tmp/demo", nil)
	if err != nil {
		t.Fatal(err)
	}
	waiterKey := "claude:dev-waiter"
	if err := st.SaveSession(ctx, store.Session{
		Key: waiterKey, Tool: "claude", SessionID: "dev-waiter", DeviceID: dev.ID,
		ProjectID: proj, Role: roles.Dev, State: store.StateParked, Parked: true,
		LastActiveAt: time.Now(), StateSince: time.Now(),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SetRole(ctx, waiterKey, roles.Dev); err != nil {
		t.Fatal(err)
	}

	// 初始正常：无告警、无推送
	if err := h.CheckFiles(); err != nil {
		t.Fatalf("初始目录应可用：%v", err)
	}
	if list, _ := st.ListActiveAlerts(ctx); len(list) != 0 {
		t.Fatalf("正常时不应有告警：%#v", list)
	}

	// 模拟目录不可读（EPERM）
	mu.Lock()
	denied = true
	mu.Unlock()
	if err := h.CheckFiles(); err == nil {
		t.Fatal("不可读时 CheckFiles 应报错")
	}

	// 模拟等待上传的会话经 /api/agent/files 上传失败
	srv := httptest.NewServer(h.Handler(nil))
	t.Cleanup(srv.Close)
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	part, _ := mw.CreateFormFile("file", "shot.png")
	_, _ = part.Write([]byte("fake-png"))
	mw.Close()
	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/agent/files", &buf)
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("X-KS-Session", waiterKey)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("不可读时上传应返 503，得到 %d", resp.StatusCode)
	}

	// 校验告警已生成且仅推送一次
	alerts, err := st.ListActiveAlerts(ctx)
	if err != nil || len(alerts) != 1 {
		t.Fatalf("应有 1 条生效告警，实际 %d (%v)", len(alerts), err)
	}
	if alerts[0].Kind != store.AlertStorage {
		t.Fatalf("告警类型应为 storage，得到 %q", alerts[0].Kind)
	}
	if runtime.GOOS == "darwin" {
		if !strings.Contains(alerts[0].Title, "无法访问") || strings.Contains(alerts[0].Detail, "无法写入") || strings.Contains(alerts[0].Detail, "无法读取") {
			t.Fatalf("附件目录标题与详情应统一为无法访问：title=%q detail=%q", alerts[0].Title, alerts[0].Detail)
		}
		if !strings.Contains(alerts[0].Summary, "Mac") {
			t.Fatalf("macOS 文案应写明去 Mac 上允许访问：%q", alerts[0].Summary)
		}
	}
	waitPushCount(t, pushes, 1)

	// 再次检查仍不可读：同一次卡住只通知一次
	_ = h.CheckFiles()
	time.Sleep(100 * time.Millisecond)
	if len(*pushes) != 1 {
		t.Fatalf("同一次不可读不应重复推送，实际收到 %d 条", len(*pushes))
	}

	// 恢复可读：告警自动消失，且等待上传的会话收到重试提醒
	mu.Lock()
	denied = false
	mu.Unlock()
	if err := h.CheckFiles(); err != nil {
		t.Fatalf("恢复后 CheckFiles 应成功：%v", err)
	}
	if alerts, _ = st.ListActiveAlerts(ctx); len(alerts) != 0 {
		t.Fatalf("恢复后告警应自动消失，仍剩 %#v", alerts)
	}
	decs, err := st.ListDecisionsKind(ctx, []string{store.DecAnswered}, 50, store.KindTell)
	if err != nil {
		t.Fatal(err)
	}
	foundWake := false
	for _, d := range decs {
		if d.SessionKey == waiterKey && d.Question == storageRecoveredTellQ && strings.Contains(d.Answer, "重试") {
			foundWake = true
			break
		}
	}
	if !foundWake {
		t.Fatalf("恢复后应向等待上传的在线会话 %s 发送重试提醒，实际记录：%#v", waiterKey, decs)
	}
}

func TestNoPMAlertDraftIgnoredRoleSwitchAndRecovery(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "hub.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	h := New(st, slog.Default())
	pushes := setupBarkCapture(t, h)
	ctx := context.Background()

	dev, err := st.CreateDevice(ctx, "mac-mini", HashToken(NewDeviceToken()))
	if err != nil {
		t.Fatal(err)
	}
	pid, err := st.ResolveProject(ctx, dev.ID, "/tmp/proj-a", nil)
	if err != nil {
		t.Fatal(err)
	}

	t0 := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)

	// 1. 没任务不告警
	h.StallSweep(ctx, t0)
	h.StallSweep(ctx, t0.Add(10*time.Minute))
	if list, _ := st.ListActiveAlerts(ctx); len(list) != 0 || len(*pushes) != 0 {
		t.Fatalf("无任务不应告警或推送：%d / %d", len(list), len(*pushes))
	}

	// 2. 只有草稿不告警
	r1, err := st.CreateRequirement(ctx, store.Requirement{ProjectID: pid, Title: "需求一", Priority: "P1", Status: store.ReqDraft})
	if err != nil {
		t.Fatal(err)
	}
	r2, err := st.CreateRequirement(ctx, store.Requirement{ProjectID: pid, Title: "需求二", Priority: "P2", Status: store.ReqDraft})
	if err != nil {
		t.Fatal(err)
	}
	h.StallSweep(ctx, t0.Add(15*time.Minute))
	h.StallSweep(ctx, t0.Add(25*time.Minute))
	if list, _ := st.ListActiveAlerts(ctx); len(list) != 0 || len(*pushes) != 0 {
		t.Fatalf("只有草稿不应告警或推送：%d / %d", len(list), len(*pushes))
	}

	// 3. 放行两条为待开始，且主调度在线运行中 -> 不告警
	if _, err := st.SetRequirementStatus(ctx, r1.ID, store.ReqReady); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SetRequirementStatus(ctx, r2.ID, store.ReqReady); err != nil {
		t.Fatal(err)
	}
	pmKey := "claude:pm-1"
	if err := st.SaveSession(ctx, store.Session{
		Key: pmKey, Tool: "claude", SessionID: "pm-1", DeviceID: dev.ID,
		ProjectID: pid, Role: roles.PM, State: store.StateRunning,
		LastActiveAt: t0, StateSince: t0,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SetRole(ctx, pmKey, roles.PM); err != nil {
		t.Fatal(err)
	}
	h.StallSweep(ctx, t0.Add(30*time.Minute))
	h.StallSweep(ctx, t0.Add(40*time.Minute))
	if list, _ := st.ListActiveAlerts(ctx); len(list) != 0 {
		t.Fatalf("主调度在线运行时不应告警：%#v", list)
	}

	// 4. 模拟主调度身份被误换成开发（R-643 兜底场景）：宽限 3 分钟内不报，满 3 分钟告警并推送一次
	if _, err := st.SetRole(ctx, pmKey, roles.Dev); err != nil {
		t.Fatal(err)
	}
	t1 := t0.Add(50 * time.Minute)
	h.StallSweep(ctx, t1)
	h.StallSweep(ctx, t1.Add(2*time.Minute))
	if list, _ := st.ListActiveAlerts(ctx); len(list) != 0 {
		t.Fatalf("宽限期内不应告警：%#v", list)
	}
	h.StallSweep(ctx, t1.Add(3*time.Minute))
	alerts, err := st.ListActiveAlerts(ctx)
	if err != nil || len(alerts) != 1 {
		t.Fatalf("满 3 分钟应出 1 条无主调度告警，得到 %d (%v)", len(alerts), err)
	}
	if alerts[0].Kind != store.AlertNoPM || len(alerts[0].ReqCodes) != 2 {
		t.Fatalf("告警内容不符：%#v", alerts[0])
	}
	if !strings.Contains(alerts[0].Title, "主调度不在线") || !strings.Contains(alerts[0].Title, r1.Code) || !strings.Contains(alerts[0].Title, r2.Code) {
		t.Fatalf("标题应写清主调度不在线及等待需求：%q", alerts[0].Title)
	}
	if alerts[0].ActionHint != "" {
		t.Fatalf("无主调度告警不应再输出重复的处理步骤框：%q", alerts[0].ActionHint)
	}
	if alerts[0].Detail != "开启主调度后会继续推进，也可以把下面的需求直接指派给在线会话。" {
		t.Fatalf("无主调度告警正文不符：%q", alerts[0].Detail)
	}
	waitPushCount(t, pushes, 1)

	// 5. 同一次卡住再次巡查不重复推送
	h.StallSweep(ctx, t1.Add(6*time.Minute))
	time.Sleep(100 * time.Millisecond)
	if len(*pushes) != 1 {
		t.Fatalf("同一次无主调度不应重复推送，得到 %d 条", len(*pushes))
	}

	// 6. 主调度恢复上线：告警自动消失
	if _, err := st.SetRole(ctx, pmKey, roles.PM); err != nil {
		t.Fatal(err)
	}
	h.StallSweep(ctx, t1.Add(7*time.Minute))
	if list, _ := st.ListActiveAlerts(ctx); len(list) != 0 {
		t.Fatalf("主调度恢复后告警应自动消失，仍剩 %#v", list)
	}
}

func TestInProgressActiveDevNotAlertedAndIdlePMAlerted(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "hub.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	h := New(st, slog.Default())
	pushes := setupBarkCapture(t, h)
	ctx := context.Background()

	dev, err := st.CreateDevice(ctx, "mac-mini", HashToken(NewDeviceToken()))
	if err != nil {
		t.Fatal(err)
	}
	pid, err := st.ResolveProject(ctx, dev.ID, "/tmp/proj-b", nil)
	if err != nil {
		t.Fatal(err)
	}
	t0 := time.Date(2026, 12, 6, 14, 0, 0, 0, time.UTC)

	// 进行中需求已有在线开发在跑，即使没有主调度也不算静默停下
	rProg, err := st.CreateRequirement(ctx, store.Requirement{ProjectID: pid, Title: "开发中的需求", Priority: "P1", Status: store.ReqInProgress})
	if err != nil {
		t.Fatal(err)
	}
	devKey := "claude:dev-run"
	if err := st.SaveSession(ctx, store.Session{
		Key: devKey, Tool: "claude", SessionID: "dev-run", DeviceID: dev.ID,
		ProjectID: pid, Role: roles.Dev, State: store.StateRunning,
		LastActiveAt: t0, StateSince: t0,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SetRole(ctx, devKey, roles.Dev); err != nil {
		t.Fatal(err)
	}
	if err := st.LinkSession(ctx, rProg.ID, devKey); err != nil {
		t.Fatal(err)
	}
	h.StallSweep(ctx, t0)
	h.StallSweep(ctx, t0.Add(5*time.Minute))
	if list, _ := st.ListActiveAlerts(ctx); len(list) != 0 {
		t.Fatalf("有开发在推进进行中需求时不应告警：%#v", list)
	}

	// 开发结束后，进行中需求无在线处理会话且无主调度 -> 3 分钟后告警并推送
	endedAt := t0.Add(6 * time.Minute)
	if err := st.SaveSession(ctx, store.Session{
		Key: devKey, Tool: "claude", SessionID: "dev-run", DeviceID: dev.ID,
		ProjectID: pid, Role: roles.Dev, State: store.StateEnded, EndedAt: &endedAt,
		LastActiveAt: endedAt, StateSince: endedAt,
	}); err != nil {
		t.Fatal(err)
	}
	h.StallSweep(ctx, endedAt)
	h.StallSweep(ctx, endedAt.Add(3*time.Minute))
	alerts, _ := st.ListActiveAlerts(ctx)
	if len(alerts) != 1 || alerts[0].Kind != store.AlertNoPM {
		t.Fatalf("无在线处理会话的进行中需求应出 no_pm 告警：%#v", alerts)
	}
	waitPushCount(t, pushes, 1)

	// 把 rProg 标为完成、新增一条未指派待开始需求，同时让主调度上线但一直处于空闲
	if _, err := st.SetRequirementStatus(ctx, rProg.ID, store.ReqDone); err != nil {
		t.Fatal(err)
	}
	rReady, err := st.CreateRequirement(ctx, store.Requirement{ProjectID: pid, Title: "无人指派的待开始", Priority: "P1", Status: store.ReqReady})
	if err != nil {
		t.Fatal(err)
	}
	pmKey := "claude:pm-idle"
	idleAt := endedAt.Add(5 * time.Minute)
	if err := st.SaveSession(ctx, store.Session{
		Key: pmKey, Tool: "claude", SessionID: "pm-idle", DeviceID: dev.ID,
		ProjectID: pid, Role: roles.PM, State: store.StateWaitReply,
		LastActiveAt: idleAt, StateSince: idleAt,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SetRole(ctx, pmKey, roles.PM); err != nil {
		t.Fatal(err)
	}
	h.StallSweep(ctx, idleAt)
	if list, _ := st.ListActiveAlerts(ctx); len(list) != 0 {
		t.Fatalf("主调度上线后原 no_pm 应消失且 idle_pm 未到 10 分钟：%#v", list)
	}
	h.StallSweep(ctx, idleAt.Add(10*time.Minute))
	alerts, _ = st.ListActiveAlerts(ctx)
	if len(alerts) != 1 || alerts[0].Kind != store.AlertIdlePM || len(alerts[0].ReqCodes) != 1 || alerts[0].ReqCodes[0] != rReady.Code {
		t.Fatalf("主调度闲置超过 10 分钟应出 idle_pm 告警：%#v", alerts)
	}
	waitPushCount(t, pushes, 2)
}

func TestAwayHoldStillPushesProgressBlocked(t *testing.T) {
	cls, reason := eventClass(notify.EventProgressBlocked)
	if cls != pushUnsure || reason == "" {
		t.Fatalf("EventProgressBlocked 在离开勿扰模式下也应归入 pushUnsure：%v %q", cls, reason)
	}
	if !notify.Wants(store.NotifyConfig{}, notify.EventProgressBlocked) {
		t.Fatal("默认通知配置应订阅 EventProgressBlocked")
	}
}

func TestDismissAlertSuppressesUntilRecovered(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "hub.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	h := New(st, slog.Default())
	srv := httptest.NewServer(h.Handler(nil))
	t.Cleanup(srv.Close)

	// 初始化登录 cookie
	setupBody, _ := json.Marshal(map[string]any{"password": "password123"})
	setupResp, err := http.Post(srv.URL+"/api/auth/setup", "application/json", bytes.NewReader(setupBody))
	if err != nil {
		t.Fatal(err)
	}
	setupResp.Body.Close()
	cookie := setupResp.Cookies()[0]

	ctx := context.Background()
	dev, err := st.CreateDevice(ctx, "mac-mini", HashToken(NewDeviceToken()))
	if err != nil {
		t.Fatal(err)
	}
	pid, err := st.ResolveProject(ctx, dev.ID, "/tmp/proj-dismiss", nil)
	if err != nil {
		t.Fatal(err)
	}
	r, err := st.CreateRequirement(ctx, store.Requirement{ProjectID: pid, Title: "等待推进需求", Priority: "P1", Status: store.ReqReady})
	if err != nil {
		t.Fatal(err)
	}

	t0 := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	h.StallSweep(ctx, t0)
	h.StallSweep(ctx, t0.Add(3*time.Minute))
	alerts, err := st.ListActiveAlerts(ctx)
	if err != nil || len(alerts) != 1 {
		t.Fatalf("应生成 1 条 no_pm 告警，得到 %d (%v)", len(alerts), err)
	}
	alertID := alerts[0].ID

	postDismiss := func(id string) int {
		req, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/alerts/"+id+"/dismiss", nil)
		req.AddCookie(cookie)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		return resp.StatusCode
	}

	// 不存在的 ID 返回 404
	if code := postDismiss("non-existent-id"); code != http.StatusNotFound {
		t.Fatalf("不存在的告警 ID 应返回 404，得到 %d", code)
	}

	// 手动忽略后立即从 active 列表消失，且重复忽略幂等返回 200
	if code := postDismiss(alertID); code != http.StatusOK {
		t.Fatalf("忽略告警应返回 200，得到 %d", code)
	}
	if code := postDismiss(alertID); code != http.StatusOK {
		t.Fatalf("重复忽略告警应幂等返回 200，得到 %d", code)
	}
	if list, _ := st.ListActiveAlerts(ctx); len(list) != 0 {
		t.Fatalf("忽略后生效告警应为空，得到 %+v", list)
	}

	// 同一轮受阻未恢复前，巡查多次也不应重新弹出
	h.StallSweep(ctx, t0.Add(6*time.Minute))
	h.StallSweep(ctx, t0.Add(12*time.Minute))
	if list, _ := st.ListActiveAlerts(ctx); len(list) != 0 {
		t.Fatalf("同一次受阻被忽略后不应在巡查时重复弹出，得到 %+v", list)
	}

	// 条件恢复（需求完成）后清理已忽略标记；后续出现新待推进需求且仍无主调度时应能再次正常提醒
	if _, err := st.SetRequirementStatus(ctx, r.ID, store.ReqDone); err != nil {
		t.Fatal(err)
	}
	h.StallSweep(ctx, t0.Add(15*time.Minute))
	if dismissed, _ := st.ListDismissedAlerts(ctx); len(dismissed) != 0 {
		t.Fatalf("条件恢复后已忽略标记应转为 resolved，残留 %+v", dismissed)
	}

	if _, err := st.CreateRequirement(ctx, store.Requirement{ProjectID: pid, Title: "新一轮待推进需求", Priority: "P1", Status: store.ReqReady}); err != nil {
		t.Fatal(err)
	}
	h.StallSweep(ctx, t0.Add(20*time.Minute))
	h.StallSweep(ctx, t0.Add(23*time.Minute))
	if list, _ := st.ListActiveAlerts(ctx); len(list) != 1 {
		t.Fatalf("恢复后再次受阻应重新出 1 条告警，得到 %+v", list)
	}
}
