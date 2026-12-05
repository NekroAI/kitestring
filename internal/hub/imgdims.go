package hub

import (
	"image"
	"os"

	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/store"
)

// withImageDims 给发进讨论的图片记下原始宽高（R-617），界面据此在图加载前按比例预留位置、不跳动。
// 读不出（格式不支持、文件缺失）就不写，界面回落到默认比例。
func (h *Hub) withImageDims(files []store.FileRef) []store.FileRef {
	out := make([]store.FileRef, len(files))
	for i, f := range files {
		out[i] = f
		if f.W > 0 || !protocol.IsImage(f.Mime) {
			continue
		}
		fh, err := os.Open(h.readPath(f.ID))
		if err != nil {
			continue
		}
		cfg, _, err := image.DecodeConfig(fh)
		fh.Close()
		if err == nil && cfg.Width > 0 && cfg.Height > 0 {
			out[i].W, out[i].H = cfg.Width, cfg.Height
		}
	}
	return out
}
