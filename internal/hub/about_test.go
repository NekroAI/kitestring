package hub

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/NekroAI/kitestring/internal/store"
	"github.com/NekroAI/kitestring/internal/version"
)

// R-544：「关于」给出版本、规整后的提交号与构建时间；检查更新只查不装。
func TestAboutAndCheckUpdate(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "hub.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	h := New(st, slog.New(slog.NewTextHandler(io.Discard, nil)))
	oldV, oldB := version.Version, version.BuildTime
	t.Cleanup(func() { version.Version, version.BuildTime = oldV, oldB })

	version.Version, version.BuildTime = "0.5.6", "2026-12-04T03:08:31Z"
	h.SetDeployCommit("227D0BA")
	if a := h.about(); a.Version != "0.5.6" || a.Commit != "227d0ba" || a.BuildTime != "2026-12-04T03:08:31Z" {
		t.Fatalf("about = %+v", a)
	}
	version.BuildTime = "垃圾"
	h.SetDeployCommit("unknown")
	if a := h.about(); a.Commit != "" || a.BuildTime != "" {
		t.Fatalf("开发构建 about = %+v", a)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/NekroAI/kitestring/releases/latest", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/NekroAI/kitestring/releases/tag/v0.6.0", http.StatusFound)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	h.updateBase = srv.URL
	out, err := h.checkUpdate(context.Background())
	if err != nil || out.Body.Status != "newer" || out.Body.Latest != "0.6.0" || out.Body.Current != "0.5.6" {
		t.Fatalf("检查更新 = %+v %v", out, err)
	}
	next := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/NekroAI/kitestring/releases/tag/v1.0.0", http.StatusFound)
	}))
	defer next.Close()
	h.updateBase = next.URL
	out, err = h.checkUpdate(context.Background())
	if err != nil || out.Body.Status != "other_major" || out.Body.Latest != "1.0.0" {
		t.Fatalf("跨代检查 = %+v %v", out, err)
	}
	h.updateBase = "http://127.0.0.1:1"
	if _, err := h.checkUpdate(context.Background()); err == nil {
		t.Fatal("连不上时应报错")
	}
}
