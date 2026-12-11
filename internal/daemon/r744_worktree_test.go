package daemon

import (
	"context"
	"testing"

	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/roles"
)

// R-744：没加 --worktree 的轻接入会话不被放进独立工作树；加了才建；开发身份遇占用的既有规则不变。
func TestNeedIsolatedWorktreeR744(t *testing.T) {
	d := &Daemon{
		waiting:   map[string]int64{"codex:busy": 1},
		waitCtx:   map[string]context.Context{},
		writeDirs: map[string]string{},
	}
	const dir = "/proj/rollcall"
	d.markWriteDirOccupied(dir, "codex:busy")
	if !d.isWriteDirOccupied(dir) {
		t.Fatal("前提：目录应已被占用")
	}
	cases := []struct {
		name string
		q    protocol.StartSessionReq
		want bool
	}{
		{"轻接入不加 --worktree，目录被占用也开在项目目录", protocol.StartSessionReq{Role: roles.Lite}, false},
		{"轻接入加 --worktree 建工作树", protocol.StartSessionReq{Role: roles.Lite, Worktree: true}, true},
		{"无身份不加 --worktree 不建", protocol.StartSessionReq{}, false},
		{"开发身份遇占用自动建（既有规则）", protocol.StartSessionReq{Role: roles.Dev}, true},
		{"开发身份显式要求建", protocol.StartSessionReq{Role: roles.Dev, Worktree: true}, true},
	}
	for _, c := range cases {
		if got := d.needIsolatedWorktree(c.q, dir); got != c.want {
			t.Errorf("%s：got %v want %v", c.name, got, c.want)
		}
	}
	if d.needIsolatedWorktree(protocol.StartSessionReq{Role: roles.Dev}, "/proj/other") {
		t.Error("开发身份在空闲目录不该建")
	}
}
