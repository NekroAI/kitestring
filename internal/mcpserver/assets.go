package mcpserver

import (
	"context"
	"fmt"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/NekroAI/kitestring/internal/assetpush"
	"github.com/NekroAI/kitestring/internal/client"
	"github.com/NekroAI/kitestring/internal/protocol"
)

// 资源库（R-351）：asset_push 与 ks asset push 同一套整理逻辑（internal/assetpush），交给 daemon 推送或排队补传。
// R-376：manifest 是 asset.json 时按素材 id 推送，先本地逐件校验并报告，有错时整批不推（skip_invalid 只推合格的），dry_run 只校验。

type assetPushIn struct {
	Manifest    string   `json:"manifest,omitempty" jsonschema:"asset.json 或放着 asset.json 的目录（推荐按 id 推）；旧按批次 manifest.json 已废弃，仅作历史兼容"`
	ID          string   `json:"id,omitempty" jsonschema:"asset.json：只推指定 id（末尾 * 按前缀，如 core:weapon.*）"`
	Docs        string   `json:"docs,omitempty" jsonschema:"推文档目录（manifest 填目录）：命名空间，如 lore；md / txt / pdf 每篇一件，id 是命名空间:相对路径，类别 / 细类取前两级目录"`
	Previews    []string `json:"previews,omitempty" jsonschema:"预览图目录（可多个）"`
	Batch       string   `json:"batch,omitempty" jsonschema:"批次名，如 G11e1"`
	Category    string   `json:"category,omitempty" jsonschema:"asset.json 只推该类别；旧 manifest 作为默认类别"`
	Categories  string   `json:"categories,omitempty" jsonschema:"类别表路径（推荐对象格式保留中文名）；不填用 .kitestring/assets.json"`
	DryRun      bool     `json:"dry_run,omitempty" jsonschema:"只本地校验、逐件报告，不推送"`
	SkipInvalid bool     `json:"skip_invalid,omitempty" jsonschema:"跳过有错素材、只推合格的（默认有错整批不推）"`
	Status      string   `json:"status,omitempty" jsonschema:"推送后状态：pending（默认待审）/ wip（制作中）；制作中完成后不填或传 pending 重推即可推进为待审"`
	Baseline    bool     `json:"baseline,omitempty" jsonschema:"已在用历史素材：自动提批准决策，批准后整批通过"`
	Requirement string   `json:"requirement,omitempty" jsonschema:"关联需求 R-x"`
	Project     string   `json:"project,omitempty" jsonschema:"目标项目名或 git remote；不填当前项目"`
	Branch      string   `json:"branch,omitempty" jsonschema:"分支；不填从 git 读"`
	Commit      string   `json:"commit,omitempty" jsonschema:"提交；不填从 git 读"`
}

const assetPushDesc = `把素材（GLB、图片含 SVG、音效 OGG/WAV、字体 TTF/OTF/WOFF2、文档 MD/TXT/PDF）推入纸鸢资源库供网页审核（同 ks asset push）。请使用 asset.json 以带命名空间的 id 推送：推荐填写 display.name 中文名（勿写在顶层 title），在 .kitestring/assets.json 用对象格式配类别与细类中文名；制作中用 status="wip"，就绪后不填或传 "pending" 重推即可从 wip 推进到 pending 待审；同系变体统一写入主素材 variants 并配 label（独立中文短名）与 note（差异说明），不要散落建独立 asset.json。支持本地逐件校验（dry_run / skip_invalid）、历史素材基线批准（baseline）、同 id 有变记新版本与离线排队补传；文档目录用 docs 填命名空间推送；旧按批次 manifest.json 已废弃（仅兼容老批次，迁新 id 后请用 ks asset supersede --map）。完整字段与写法见 ks help asset 与 ks asset help，3D 组合挂件见 ks help asset compose。`

func (t *tools) registerAssets(s *mcp.Server) {
	mcp.AddTool(s, &mcp.Tool{Name: "asset_push", Description: assetPushDesc},
		func(ctx context.Context, req *mcp.CallToolRequest, in assetPushIn) (*mcp.CallToolResult, any, error) {
			if in.Manifest != "" && (in.Docs != "" || assetpush.IsAssetJSON(in.Manifest)) {
				p, rep, err := assetpush.BuildByID(assetpush.IDOptions{Paths: []string{in.Manifest}, Docs: in.Docs, Previews: in.Previews, Batch: in.Batch, Categories: in.Categories, OnlyCat: in.Category, OnlyID: in.ID, SkipInvalid: in.SkipInvalid,
					Status: in.Status, Branch: in.Branch, Commit: in.Commit, Project: in.Project, Requirement: in.Requirement, SessionKey: t.sessionKey(ctx, req)})
				if err != nil {
					return nil, nil, err
				}
				report := assetpush.ReportText(rep)
				bad := rep.Bad()
				switch {
				case in.DryRun:
					return text(report + "（dry_run：只校验，没有推送）"), nil, nil
				case bad > 0 && !in.SkipInvalid:
					return text(report + fmt.Sprintf("有 %d 件素材有错，整批没有推送：改好后重推，或用 skip_invalid 只推合格的。", bad)), nil, nil
				case len(p.Items) == 0:
					return text(report + "没有合格的素材，没有推送。"), nil, nil
				}
				p.Baseline = in.Baseline
				var out protocol.AssetPushReply
				if err := client.New(15*time.Minute).Do(ctx, "POST", "/assets/push", p, &out); err != nil {
					return nil, nil, err
				}
				return text(report + assetpush.Text(p, out, nil)), nil, nil
			}
			p, notes, err := assetpush.Build(assetpush.Options{Manifest: in.Manifest, Previews: in.Previews, Batch: in.Batch, Category: in.Category, Status: in.Status,
				Branch: in.Branch, Commit: in.Commit, Project: in.Project, Requirement: in.Requirement, SessionKey: t.sessionKey(ctx, req)})
			if err != nil {
				return nil, nil, err
			}
			if in.DryRun {
				return text(assetpush.DryRunText(p, notes)), nil, nil
			}
			p.Baseline = in.Baseline
			var out protocol.AssetPushReply
			if err := client.New(15*time.Minute).Do(ctx, "POST", "/assets/push", p, &out); err != nil {
				return nil, nil, err
			}
			return text(assetpush.Text(p, out, notes)), nil, nil
		})
}
