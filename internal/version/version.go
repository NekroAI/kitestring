// Package version 保存构建时注入的版本信息。
package version

// 由 -ldflags "-X github.com/NekroAI/kitestring/internal/version.Version=..." 注入。
// BuildTime 是构建时间（UTC，RFC 3339，如 2026-12-04T03:08:31Z），网页「关于」显示（R-544）。
var (
	Version   = "dev"
	Commit    = "unknown"
	BuildTime = ""
)
