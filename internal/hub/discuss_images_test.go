package hub

import (
	"bytes"
	"encoding/hex"
	"image"
	"image/png"
	"os"
	"testing"

	"github.com/NekroAI/kitestring/internal/store"
)

// R-617：一条消息带多个附件只出一条消息；图片附件记下宽高，非图片不记。
func TestDiscussMultiFilesOneMessageWithDims(t *testing.T) {
	e := newDiscussEnv(t)
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 30, 20))); err != nil {
		t.Fatal(err)
	}
	mk := func(name, mime string, data []byte) string {
		f, err := e.st.CreateFile(e.ctx, name, mime, hex.EncodeToString(data[:4]), int64(len(data)), "device:x")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(e.h.filePath(f.ID), data, 0o644); err != nil {
			t.Fatal(err)
		}
		return f.ID
	}
	ids := []string{mk("a.png", "image/png", buf.Bytes()), mk("b.png", "image/png", buf.Bytes()), mk("n.md", "text/markdown", []byte("# x\n"))}
	var out struct {
		Message struct {
			Seq   int `json:"seq"`
			Files []struct {
				ID   string `json:"id"`
				Mime string `json:"mime"`
				W    int    `json:"w"`
				H    int    `json:"h"`
			} `json:"files"`
		} `json:"message"`
	}
	before := len(listMsgs(t, e))
	e.mustJSON(e.a("POST", "/api/agent/discussions/"+e.code+"/messages", map[string]any{"session_key": e.pmKey, "text": "三个附件", "files": ids}), 200, &out)
	if after := len(listMsgs(t, e)); after != before+1 {
		t.Fatalf("三个附件应只出一条消息：%d -> %d", before, after)
	}
	if len(out.Message.Files) != 3 {
		t.Fatalf("应带 3 个附件：%+v", out.Message.Files)
	}
	for _, f := range out.Message.Files {
		img := f.Mime == "image/png"
		if img && (f.W != 30 || f.H != 20) || !img && (f.W != 0 || f.H != 0) {
			t.Fatalf("图片应记宽高、其它不记：%+v", f)
		}
	}
}

func listMsgs(t *testing.T, e *discussEnv) []store.DiscussMessage {
	t.Helper()
	c, err := e.h.loadDiscuss(e.ctx, e.code)
	if err != nil {
		t.Fatal(err)
	}
	ms, err := e.st.DiscussMessagesAfter(e.ctx, c.d.ID, 0, 1000)
	if err != nil {
		t.Fatal(err)
	}
	return ms
}
