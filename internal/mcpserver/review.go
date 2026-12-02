package mcpserver

import (
	"context"
	"fmt"
	"net/url"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/NekroAI/kitestring/internal/blocks"
)

// 审查意见（R-88）：审查员会话用 review_submit 把审查意见挂到需求上，不改需求状态。
// R-232 起评审还做验证：结果用 verdict + checklist 块 + 带标题和框的截图交，和证据同样的结构；
// 提交评审的待验收需求，这时才进用户的验收卡，有不通过的纸鸢通知主调度（R-237）。

type reviewIn struct {
	Ref     string           `json:"ref" jsonschema:"需求编号（如 R-12）或 ID"`
	Verdict string           `json:"verdict,omitempty" jsonschema:"一句结论（≤40 字）"`
	Blocks  []map[string]any `json:"blocks,omitempty" jsonschema:"表达块（验证结果放 checklist 逐条 pass / fail / ask + why + see，可附 figure / compare），字段见 ks help blocks"`
	Summary string           `json:"summary,omitempty" jsonschema:"审查意见正文（结论在前、按严重度排序、实测与推测分开）；给了 verdict 与 blocks 可不写"`
	Details string           `json:"details,omitempty" jsonschema:"怎么验的（测试命令、演示环境），默认折叠"`
	Images  []any            `json:"images,omitempty" jsonschema:"截图：{path, title, boxes?:[{x,y,w,h,label,criterion?}]}（0～1 比例坐标）或路径字符串"`
}

func (t *tools) registerReview(s *mcp.Server) {
	mcp.AddTool(s, &mcp.Tool{Name: "review_submit", Description: "评审（Rev）提交审查与验证结果（不改代码和需求状态，仅评审会话可用）：推荐 verdict + checklist（只读代码未实测写 ask）+ images（标题 + boxes）+ details；有 fail 纸鸢自动通知主调度；旧版 MCP 无 blocks/images 时用 ks req review 兜底。\n" + blocksShortGuide + "详见 ks help evidence。"},
		func(ctx context.Context, req *mcp.CallToolRequest, in reviewIn) (*mcp.CallToolResult, any, error) {
			key := t.sessionKey(ctx, req)
			if key == "" {
				return nil, nil, fmt.Errorf("无法识别当前会话")
			}
			body := map[string]any{"session_key": key, "summary": in.Summary, "verdict": in.Verdict, "details": in.Details}
			dropEmpty(body)
			cache := map[string]string{}
			if len(in.Images) > 0 {
				if err := blocks.LocalizeImages(in.Images, cache, func(p string) (string, error) {
					up, err := t.upload(ctx, []string{p})
					if err != nil {
						return "", err
					}
					return up[0], nil
				}); err != nil {
					return nil, nil, err
				}
				body["images"] = in.Images
			}
			if err := t.addBlocks(ctx, body, in.Blocks, cache); err != nil {
				return nil, nil, err
			}
			var out struct {
				reqView
				Review *struct {
					State string `json:"state"`
				} `json:"review"`
				BlockWarnings []string `json:"block_warnings"`
				ImageHints    []string `json:"image_hints"`
			}
			if err := t.c.Do(ctx, "POST", "/agent/requirements/"+url.PathEscape(in.Ref)+"/reviews", body, &out); err != nil {
				return nil, nil, err
			}
			msg := fmt.Sprintf("%s 已挂上审查意见（共 %d 条）；需求状态仍是%s，验收由用户决定。", out.Code, len(out.Reviews), zh(out.Status))
			if out.Review != nil && out.Review.State == "done" {
				msg += "这条需求已进用户的验收卡，卡上带你的结论；有不通过的已通知主调度。"
			}
			msg += blockWarnings(out.BlockWarnings)
			msg += imageHints(out.ImageHints)
			return text(msg), nil, nil
		})
}
