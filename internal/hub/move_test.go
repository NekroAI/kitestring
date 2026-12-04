package hub

import (
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/store"
)

// 指派给其他项目的会话（R-539）：确认后先把需求移到会话所在的项目，再照常指派；会话同项目或没有项目时不动。
func TestMoveToSessionProject(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "hub.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	h := New(st, slog.New(slog.NewTextHandler(io.Discard, nil)))
	bg := context.Background()
	d, err := st.CreateDevice(bg, "mac", "h1")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	a, b := protocol.NewID(), protocol.NewID()
	for _, p := range [][2]string{{a, "甲"}, {b, "乙"}} {
		if _, err := st.DB().Exec(`INSERT INTO projects(id, name, created_at) VALUES(?, ?, ?)`, p[0], p[1], now); err != nil {
			t.Fatal(err)
		}
	}
	for _, x := range [][2]string{{"claude:b", b}, {"claude:none", ""}} {
		var proj any
		if x[1] != "" {
			proj = x[1]
		}
		if _, err := st.DB().Exec(`INSERT INTO sessions(key, tool, session_id, device_id, project_id, role, title, state, started_at, last_active_at) VALUES(?, 'claude', ?, ?, ?, 'dev', ?, 'idle', ?, ?)`, x[0], x[0], d.ID, proj, x[0], now, now); err != nil {
			t.Fatal(err)
		}
	}
	r, err := st.CreateRequirement(bg, store.Requirement{ProjectID: a, Title: "跨项目", Status: store.ReqDraft, Priority: "P2"})
	if err != nil {
		t.Fatal(err)
	}
	if err := h.moveToSessionProject(bg, r.Code, "claude:none"); err != nil {
		t.Fatal(err)
	}
	if got, _ := st.GetRequirement(bg, r.ID); got.ProjectID != a {
		t.Fatalf("会话没有项目时不该移动，实际 %q", got.ProjectID)
	}
	if err := h.moveToSessionProject(bg, r.Code, "claude:b"); err != nil {
		t.Fatal(err)
	}
	if got, _ := st.GetRequirement(bg, r.ID); got.ProjectID != b {
		t.Fatalf("应移到会话所在的乙，实际 %q", got.ProjectID)
	}
	dec, err := h.assign(bg, r.Code, "claude:b", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if dec.ProjectID != b {
		t.Fatalf("指派记录应记在乙，实际 %q", dec.ProjectID)
	}
	if err := h.moveToSessionProject(bg, r.Code, "claude:nope"); err == nil {
		t.Fatal("会话不存在应当报错")
	}
}
