package hub

import (
	"context"
	"fmt"
	"strings"

	"github.com/NekroAI/kitestring/internal/blocks"
	"github.com/NekroAI/kitestring/internal/store"
)

// blockFile 把表达块里写的附件 ID（也接受 file:ID、/api/files/ID 这类写法）解析成附件（R-97）。
func (h *Hub) blockFile(ctx context.Context) blocks.Resolver {
	return func(ref string) (blocks.File, bool) {
		id := ref
		if i := strings.LastIndexAny(id, ":/"); i >= 0 {
			id = id[i+1:]
		}
		f, err := h.store.GetFile(ctx, id)
		if err != nil {
			return blocks.File{}, false
		}
		return blocks.File(f), true
	}
}

// mergeFiles 把块里引用的图并进证据附件（去重），旧界面、截图类证据的检查和 req_get 都能看到它们。
func mergeFiles(files []store.FileRef, extra []blocks.File) []store.FileRef {
	seen := map[string]int{}
	for i, f := range files {
		seen[f.ID] = i
	}
	for _, f := range extra {
		i, ok := seen[f.ID]
		if !ok {
			seen[f.ID] = len(files)
			files = append(files, store.FileRef(f))
			continue
		}
		// 同一张图先在 files 里没写标题、又在 images / 块里写了：补上标题和改动框（R-183）
		if files[i].Title == "" {
			files[i].Title = f.Title
		}
		if len(files[i].Boxes) == 0 {
			files[i].Boxes = f.Boxes
		}
	}
	return files
}

// pointsAnswer 把多点决策的逐点选择与逐点附言拼成答复文本（R-112、R-433），逐点注入 Agent 的上下文：
//
//	批准，按以下选择：
//	1. 旧 PM 被接管后变成什么？ → 无身份（附言：交接要留痕）
//	2. 每轮拦几次就放行？ → 2 次
//	附言：……
func pointsAnswer(d store.Decision, choices []int, pointNotes []string, note string, reject bool) (string, error) {
	note = strings.TrimSpace(note)
	if reject {
		if note != "" {
			return "拒绝：" + note, nil
		}
		return "拒绝", nil
	}
	if len(choices) != len(d.Points) {
		return "", fmt.Errorf("%s 有 %d 个要决策的点，收到 %d 个选择", d.Code, len(d.Points), len(choices))
	}
	var b strings.Builder
	if d.Approval {
		b.WriteString("批准，按以下选择：")
	} else {
		b.WriteString("按以下选择：")
	}
	inline := strings.NewReplacer("\r\n", " ", "\n", " ", "\r", " ")
	for i, p := range d.Points {
		c := choices[i]
		if c < 0 || c >= len(p.Items) {
			return "", fmt.Errorf("第 %d 个点「%s」还没选", i+1, p.Title)
		}
		title := p.Title
		if p.Requirement != "" {
			title = "[" + p.Requirement + "] " + title
		}
		fmt.Fprintf(&b, "\n%d. %s → %s", i+1, title, p.Items[c].Label)
		if i < len(pointNotes) {
			if pn := strings.TrimSpace(inline.Replace(pointNotes[i])); pn != "" {
				fmt.Fprintf(&b, "（附言：%s）", pn)
			}
		}
	}
	if note != "" {
		b.WriteString("\n附言：" + note)
	}
	return b.String(), nil
}
