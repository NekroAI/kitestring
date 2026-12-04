package store

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/NekroAI/kitestring/internal/protocol"
)

// 删除设备（R-92）：未吊销不能删；吊销后删除释放名称、从列表消失，历史会话保留。
func TestDeleteDevice(t *testing.T) {
	ctx := context.Background()
	s, err := Open(filepath.Join(t.TempDir(), "ks.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	d, err := s.CreateDevice(ctx, "mac", "h1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB().Exec(`INSERT INTO sessions(key, tool, session_id, device_id, state, started_at, last_active_at) VALUES('claude:a','claude','a',?, 'idle', ?, ?)`, d.ID, now(), now()); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteDevice(ctx, d.ID); !errors.Is(err, ErrDeviceActive) {
		t.Fatalf("未吊销应拒绝删除：%v", err)
	}
	if _, err := s.CreateDevice(ctx, "mac", "h2"); err == nil {
		t.Fatal("名称被占用时不应能同名新增")
	}
	if err := s.RevokeDevice(ctx, d.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteDevice(ctx, d.ID); err != nil {
		t.Fatal(err)
	}
	if devs, _ := s.ListDevices(ctx); len(devs) != 0 {
		t.Fatalf("删除后列表应为空：%+v", devs)
	}
	if _, err := s.CreateDevice(ctx, "mac", "h3"); err != nil {
		t.Fatalf("删除后应可同名新增：%v", err)
	}
	if _, err := s.GetSession(ctx, "claude:a"); err != nil {
		t.Fatalf("历史会话应保留：%v", err)
	}
	if err := s.DeleteDevice(ctx, "nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("不存在应 404：%v", err)
	}
}

// 设备上报加速地址链路状态（R-554）：Hello 带状态存入，事件心跳不覆盖，MsgAccel 更新，老版本不上报时清空为 nil。
func TestDeviceAccelPersistence(t *testing.T) {
	ctx := context.Background()
	s, err := Open(filepath.Join(t.TempDir(), "ks.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	d, err := s.CreateDevice(ctx, "mini", "h1")
	if err != nil {
		t.Fatal(err)
	}
	if d.Accel != nil {
		t.Fatalf("新建设备 accel 应为 nil：%+v", d.Accel)
	}
	// 新版 daemon 上报 Hello 带 accel
	if err := s.SetDeviceOnline(ctx, d.ID, true, &protocol.Hello{
		Version: "0.6.0", Hostname: "mini", Platform: "darwin/arm64",
		Accel: &protocol.DeviceAccel{State: "on"},
	}); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetDevice(ctx, d.ID)
	if err != nil || got.Accel == nil || got.Accel.State != "on" {
		t.Fatalf("Hello 上报 on 应落库：%+v %v", got.Accel, err)
	}
	// 心跳 / 事件上报（hello == nil）不应清空已存的 accel
	if err := s.SetDeviceOnline(ctx, d.ID, true, nil); err != nil {
		t.Fatal(err)
	}
	got, _ = s.GetDevice(ctx, d.ID)
	if got.Accel == nil || got.Accel.State != "on" {
		t.Fatalf("hello==nil 不应覆盖 accel：%+v", got.Accel)
	}
	// SetDeviceAccel 更新为 down（带 retry_at 与长错误简述裁剪）
	retry := time.Date(2026, 12, 4, 7, 50, 0, 0, time.UTC)
	longErr := "探测失败：\n" + strings.Repeat("错", 200)
	if err := s.SetDeviceAccel(ctx, d.ID, &protocol.DeviceAccel{State: "down", RetryAt: &retry, LastError: longErr}); err != nil {
		t.Fatal(err)
	}
	got, _ = s.GetDevice(ctx, d.ID)
	if got.Accel == nil || got.Accel.State != "down" || got.Accel.RetryAt == nil || !got.Accel.RetryAt.Equal(retry) {
		t.Fatalf("SetDeviceAccel down 不对：%+v", got.Accel)
	}
	if strings.Contains(got.Accel.LastError, "\n") || len([]rune(got.Accel.LastError)) > 161 {
		t.Fatalf("last_error 应裁剪为单行简述：%q", got.Accel.LastError)
	}
	// 非法 state 归一为 unknown
	if err := s.SetDeviceAccel(ctx, d.ID, &protocol.DeviceAccel{State: "bogus"}); err != nil {
		t.Fatal(err)
	}
	got, _ = s.GetDevice(ctx, d.ID)
	if got.Accel == nil || got.Accel.State != "unknown" {
		t.Fatalf("非法 state 应归一为 unknown：%+v", got.Accel)
	}
	// 老版本 ks 重连（Hello.Accel == nil）：清空为 nil，网页据此显示「未知（设备版本较旧）」
	if err := s.SetDeviceOnline(ctx, d.ID, true, &protocol.Hello{Version: "0.5.6", Hostname: "mini", Platform: "darwin/arm64"}); err != nil {
		t.Fatal(err)
	}
	got, _ = s.GetDevice(ctx, d.ID)
	if got.Accel != nil {
		t.Fatalf("老版本 Hello 不带 accel 应清空为 nil：%+v", got.Accel)
	}
}
