package store

import (
	"context"
	"errors"
	"testing"

	"github.com/NekroAI/kitestring/internal/protocol"
)

// R-535：项目印的颜色存在项目上，色名不在色板里整条拒绝，空字符串恢复自动。
func TestSetProjectColor(t *testing.T) {
	ctx := context.Background()
	st := openTest(t)
	dev, err := st.CreateDevice(ctx, "mac", "hash1")
	if err != nil {
		t.Fatal(err)
	}
	p1, err := st.ResolveProject(ctx, dev.ID, "/repo/a", &protocol.Git{Available: true, Root: "/repo/a", Remote: "github.com/acme/a"})
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := st.GetProject(ctx, p1); got.Color != "" {
		t.Fatalf("新项目默认应为自动（空），got %q", got.Color)
	}
	if err := st.SetProjectColor(ctx, p1, "violet"); err != nil {
		t.Fatalf("set violet: %v", err)
	}
	if got, _ := st.GetProject(ctx, p1); got.Color != "violet" {
		t.Fatalf("GetProject color = %q, want violet", got.Color)
	}
	list, err := st.ListProjects(ctx)
	if err != nil || len(list) != 1 || list[0].Color != "violet" {
		t.Fatalf("ListProjects color = %+v err=%v", list, err)
	}
	if err := st.SetProjectColor(ctx, p1, "#ff0000"); err == nil {
		t.Fatal("不在色板里的颜色应被拒绝")
	}
	if got, _ := st.GetProject(ctx, p1); got.Color != "violet" {
		t.Fatalf("被拒绝后颜色不应改变，got %q", got.Color)
	}
	if err := st.SetProjectColor(ctx, p1, ""); err != nil {
		t.Fatalf("恢复自动: %v", err)
	}
	if got, _ := st.GetProject(ctx, p1); got.Color != "" {
		t.Fatalf("恢复自动后应为空，got %q", got.Color)
	}
	if err := st.SetProjectColor(ctx, "nope", "jade"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("不存在的项目应返回 ErrNotFound，got %v", err)
	}
}

// R-535：颜色列刚补上时，只给名为 kitestring 的项目配朱砂；已有颜色的不动，其余项目保持自动。
func TestFillProjectColor(t *testing.T) {
	ctx := context.Background()
	st := openTest(t)
	dev, err := st.CreateDevice(ctx, "mac", "hash1")
	if err != nil {
		t.Fatal(err)
	}
	ks, _ := st.ResolveProject(ctx, dev.ID, "/repo/kitestring", &protocol.Git{Available: true, Root: "/repo/kitestring", Remote: "github.com/acme/kitestring"})
	other, _ := st.ResolveProject(ctx, dev.ID, "/repo/other", &protocol.Git{Available: true, Root: "/repo/other", Remote: "github.com/acme/other"})
	if p, _ := st.GetProject(ctx, ks); p.Name != "kitestring" {
		t.Fatalf("项目名应取目录名，got %q", p.Name)
	}
	if err := fillProjectColor(st.DB()); err != nil {
		t.Fatal(err)
	}
	if p, _ := st.GetProject(ctx, ks); p.Color != "cinnabar" {
		t.Fatalf("kitestring 应配朱砂，got %q", p.Color)
	}
	if p, _ := st.GetProject(ctx, other); p.Color != "" {
		t.Fatalf("其余项目应保持自动，got %q", p.Color)
	}
	// 用户改过的颜色不被覆盖
	if err := st.SetProjectColor(ctx, ks, "teal"); err != nil {
		t.Fatal(err)
	}
	if err := fillProjectColor(st.DB()); err != nil {
		t.Fatal(err)
	}
	if p, _ := st.GetProject(ctx, ks); p.Color != "teal" {
		t.Fatalf("已有颜色不应被覆盖，got %q", p.Color)
	}
}
