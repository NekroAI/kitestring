package hub

import (
	"context"
	"net/http"
	"time"

	"github.com/NekroAI/kitestring/internal/selfupdate"
	"github.com/NekroAI/kitestring/internal/store"
	"github.com/NekroAI/kitestring/internal/version"
	"github.com/danielgtaylor/huma/v2"
)

// 设置「关于」（R-544）：正在运行的 Hub 的版本、提交号与构建时间，以及一键检查更新。

// AboutInfo 是正在运行的 Hub 的构建信息。
type AboutInfo struct {
	Version   string `json:"version" doc:"版本号；发布版是 X.Y.Z，源码构建是 git describe 的结果（如 0.5.6-15-g227d0ba）"`
	Commit    string `json:"commit" doc:"构建时的提交号（短），开发构建为空"`
	BuildTime string `json:"build_time" doc:"构建时间（UTC，RFC 3339），开发构建为空"`
}

type aboutOut struct{ Body AboutInfo }

// UpdateCheck 是一次检查更新的结果。
type UpdateCheck struct {
	Current string `json:"current" doc:"当前版本"`
	Latest  string `json:"latest" doc:"最新发布版（不带前导 v）"`
	Status  string `json:"status" enum:"latest,newer,ahead,dev,other_major" doc:"latest 已是最新；newer 有新版本；ahead 比最新发布版还新；dev 源码构建，不和发布版比；other_major 其他主版本，仅提示"`
}

type updateCheckOut struct{ Body UpdateCheck }

func (h *Hub) about() AboutInfo {
	bt := ""
	if t, err := time.Parse(time.RFC3339, version.BuildTime); err == nil {
		bt = t.UTC().Format(time.RFC3339)
	}
	return AboutInfo{Version: version.Version, Commit: store.NormSHA(h.deploy), BuildTime: bt}
}

func (h *Hub) checkUpdate(ctx context.Context) (*updateCheckOut, error) {
	r, err := selfupdate.Check(ctx, selfupdate.Options{Base: h.updateBase, Current: version.Version})
	if err != nil {
		return nil, huma.Error502BadGateway(err.Error())
	}
	return &updateCheckOut{Body: UpdateCheck{Current: r.Current, Latest: r.Latest, Status: r.Status}}, nil
}

func (h *Hub) registerAboutWeb(api huma.API) {
	huma.Register(api, huma.Operation{OperationID: "get-about", Method: http.MethodGet, Path: "/api/about", Tags: []string{"settings"},
		Summary: "正在运行的 Hub 的版本、提交号与构建时间（设置「关于」，R-544）"},
		func(context.Context, *struct{}) (*aboutOut, error) { return &aboutOut{Body: h.about()}, nil })
	huma.Register(api, huma.Operation{OperationID: "check-update", Method: http.MethodPost, Path: "/api/about/check-update", Tags: []string{"settings"},
		Summary: "查 GitHub 上的最新发布版并和当前版本比较，只查不装（R-544）"},
		func(ctx context.Context, _ *struct{}) (*updateCheckOut, error) { return h.checkUpdate(ctx) })
}
