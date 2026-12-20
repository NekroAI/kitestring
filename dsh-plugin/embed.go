// Package dshplugin 将纯 JS 的 DeepSeek Harness（DSH）Host 插件随二进制内嵌，
// 供 `ks install dsh` 与 `ks update` 在 macOS / Linux / Windows 上直接释放，无需另行拉取仓库源码。
package dshplugin

import "embed"

// FS 包含 kitestring-dsh 运行所需的全部文件（不含测试与说明文档）。
//
//go:embed package.json index.js lib/*.js
var FS embed.FS
