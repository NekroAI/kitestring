package protocol

import (
	"reflect"
	"testing"
)

func TestReqCodesIn(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want []string
	}{
		{
			name: "mixed codes with dedup and boundaries",
			in:   "feat: x（R-12）、r-3 与 R-12 / HR-4 / R-5a R-007",
			want: []string{"R-12", "R-3", "R-7"},
		},
		{
			name: "relay doing with single req",
			in:   "正在实现 R-466 换班逻辑，分支 feat/r466",
			want: []string{"R-466"},
		},
		{
			name: "relay doing with multiple reqs",
			in:   "先完成 R-466，再继续 R-467 验收",
			want: []string{"R-466", "R-467"},
		},
		{
			name: "no req code",
			in:   "修复构建脚本并跑全量单测",
			want: nil,
		},
		{
			name: "zero only ignored",
			in:   "R-000",
			want: nil,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := ReqCodesIn(tc.in)
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("ReqCodesIn(%q) = %v, want %v", tc.in, got, tc.want)
			}
		})
	}
}
