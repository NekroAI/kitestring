package protocol

import (
	"fmt"
	"slices"
	"strings"
)

// ks wait 可订阅的项目事件（R-164）：别的会话提决策、交验收、设为受阻、交阶段小结时，订阅了的会话被唤醒并收到一句说明。
// 只是告诉，不是派活；不进用户收件箱、不推送。
// R-507：额外支持 hook:<来源>[:<关联号>]，会话提交外部作业后挂着等，对应事件到达时按规则直接唤醒。
const (
	OnDecision   = "decision" // 有会话向用户提了决策
	OnReview     = "review"   // 需求进入待验收
	OnBlocked    = "blocked"  // 需求被设为受阻
	OnStage      = "stage"    // 计划阶段交了小结
	OnSettings   = "settings" // 用户在网页上改了项目设置（放行开关、自动派发、授权窗口）（R-171）
	OnStatus     = "status"   // 用户在网页上改了需求状态（R-171）
	OnNone       = "none"     // 不订阅
	OnDefault    = "default"  // 按身份的默认订阅
	OnHookPrefix = "hook:"    // 等待外部事件（R-507）：hook:<来源>[:<关联号>]
)

// HookWaitTarget 表示一条 hook:<来源>[:<关联号>] 等待目标（R-507）。
type HookWaitTarget struct {
	Source string `json:"source"`
	Corr   string `json:"corr,omitempty"`
}

// WaitOnKinds 是全部可订阅的事件，按展示顺序。
var WaitOnKinds = []string{OnDecision, OnReview, OnBlocked, OnStage, OnSettings, OnStatus}

// ParseHookWaitToken 解析单个 hook:<来源>[:<关联号>] 令牌。
func ParseHookWaitToken(raw string) (HookWaitTarget, bool, error) {
	raw = strings.TrimSpace(raw)
	if !strings.HasPrefix(strings.ToLower(raw), OnHookPrefix) {
		return HookWaitTarget{}, false, nil
	}
	rest := raw[len(OnHookPrefix):]
	src, corr, hasCorr := strings.Cut(rest, ":")
	src = strings.ToLower(strings.TrimSpace(src))
	if src == "" || !ValidHookSlug(src) {
		return HookWaitTarget{}, true, fmt.Errorf("--on %q 来源名不合法：只能用小写字母、数字、- 和 _，且以字母或数字开头", raw)
	}
	if hasCorr {
		corr = strings.TrimSpace(corr)
		if corr == "" || strings.ContainsAny(corr, ", \t\r\n") {
			return HookWaitTarget{}, true, fmt.Errorf("--on %q 关联号不能为空或含空白与逗号", raw)
		}
	}
	return HookWaitTarget{Source: src, Corr: corr}, true, nil
}

// ValidHookSlug 检查接收地址来源标识（slug）是否合法。
func ValidHookSlug(s string) bool {
	if len(s) == 0 || len(s) > 48 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		isAlphaNum := (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9')
		if i == 0 && !isAlphaNum {
			return false
		}
		if !isAlphaNum && c != '-' && c != '_' {
			return false
		}
	}
	return true
}

// ParseHookWaitItems 从已规整的 wait_on 串中提取全部 hook:<来源>[:<关联号>] 目标。
func ParseHookWaitItems(s string) []HookWaitTarget {
	var out []HookWaitTarget
	for _, p := range strings.Split(s, ",") {
		if t, isHook, err := ParseHookWaitToken(p); isHook && err == nil {
			out = append(out, t)
		}
	}
	return out
}

// ParseWaitOn 规整 --on 的值：去重、按固定顺序排列；"none" / "default" 只能单独使用；支持 hook:<来源>[:<关联号>]。
func ParseWaitOn(s string) (string, error) {
	var picked []string
	var hooks []string
	special := ""
	for _, raw := range strings.Split(s, ",") {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		if t, isHook, err := ParseHookWaitToken(raw); isHook {
			if err != nil {
				return "", err
			}
			norm := OnHookPrefix + t.Source
			if t.Corr != "" {
				norm += ":" + t.Corr
			}
			if !slices.Contains(hooks, norm) {
				hooks = append(hooks, norm)
			}
			continue
		}
		p := strings.ToLower(raw)
		switch {
		case p == OnNone || p == OnDefault:
			special = p
		case slices.Contains(WaitOnKinds, p):
			if !slices.Contains(picked, p) {
				picked = append(picked, p)
			}
		default:
			return "", fmt.Errorf("--on 不认识 %q：可选 %s、hook:<来源>[:<关联号>]，或 none（不订阅）、default（按身份默认）", p, strings.Join(WaitOnKinds, ","))
		}
	}
	if special != "" {
		if len(picked) > 0 || len(hooks) > 0 {
			return "", fmt.Errorf("--on %s 只能单独使用", special)
		}
		return special, nil
	}
	if len(picked) == 0 && len(hooks) == 0 {
		return "", fmt.Errorf("--on 至少写一种事件：%s 或 hook:<来源>[:<关联号>]", strings.Join(WaitOnKinds, ","))
	}
	out := []string{}
	for _, k := range WaitOnKinds {
		if slices.Contains(picked, k) {
			out = append(out, k)
		}
	}
	out = append(out, hooks...)
	return strings.Join(out, ","), nil
}
