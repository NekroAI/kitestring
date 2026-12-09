package mcpserver

import (
	"strings"
	"testing"
)

// R-701：MCP asset_push 工具说明应明确新推送规范，无旧误导示例。
func TestAssetPushDescR701(t *testing.T) {
	for _, want := range []string{"display.name", ".kitestring/assets.json", "wip", "pending", "label", "note", "已废弃"} {
		if !strings.Contains(assetPushDesc, want) {
			t.Errorf("assetPushDesc 缺少 R-701 指引 %q", want)
		}
	}
	for _, bad := range []string{"不想填就别填", "没有就别填", "仍兼容"} {
		if strings.Contains(assetPushDesc, bad) {
			t.Errorf("assetPushDesc 不应包含旧文案 %q", bad)
		}
	}
}
