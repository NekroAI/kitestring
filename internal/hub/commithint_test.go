package hub

import (
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/roles"
	"github.com/NekroAI/kitestring/internal/store"
)

// 验收后提交提示（R-473）：需求已有提交关联记录时不提示；没有记录照旧提示。
func TestCommitHintSkipsLinkedCommits(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "hub.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	h := New(st, slog.New(slog.NewTextHandler(io.Discard, nil)))
	dev, err := st.CreateDevice(ctx, "mac-r473", "tok")
	if err != nil {
		t.Fatal(err)
	}
	projID, err := st.ResolveProject(ctx, dev.ID, "/repo/r473", nil)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	pmKey := "agy:pm-r473"
	if err := st.SaveSession(ctx, store.Session{Key: pmKey, Tool: protocol.ToolAgy, SessionID: "pm-r473", DeviceID: dev.ID, ProjectID: projID, State: store.StateParked, Parked: true, StartedAt: now, StateSince: now, LastActiveAt: now}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SetRole(ctx, pmKey, roles.PM); err != nil {
		t.Fatal(err)
	}
	p, err := st.GetProject(ctx, projID)
	if err != nil {
		t.Fatal(err)
	}
	p.CommitOnAccept = true
	if err := st.UpdateProject(ctx, p); err != nil {
		t.Fatal(err)
	}
	mk := func(title string) store.Requirement {
		r, err := st.CreateRequirement(ctx, store.Requirement{ProjectID: projID, Title: title, Status: store.ReqDone})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	linked, bare := mk("已合入"), mk("没提交")
	if err := st.LinkCommit(ctx, projID, pmKey, strings.Repeat("a", 40), "feat: x", linked.Code); err != nil {
		t.Fatal(err)
	}
	if to := h.commitHint(ctx, linked, "状态变了"); to != "" {
		t.Fatalf("已有提交记录不应提示：%s", to)
	}
	if to := h.commitHint(ctx, bare, "状态变了"); to != pmKey {
		t.Fatalf("没有提交记录应照旧提示 PM：%q", to)
	}
}
