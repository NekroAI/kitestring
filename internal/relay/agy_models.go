package relay

import (
	"encoding/json"
	"fmt"
	"strings"
)

// acpModel 是 agy acp session/new 返回的一个可选模型（models.availableModels[]）。
type acpModel struct {
	ID   string `json:"modelId"`
	Name string `json:"name"`
}

// acpSessionModels 是 session/new（或 session/resume）结果里的模型信息。
type acpSessionModels struct {
	Available []acpModel `json:"availableModels"`
	Current   string     `json:"currentModelId"`
}

func parseACPSessionModels(raw json.RawMessage) acpSessionModels {
	var out struct {
		Models acpSessionModels `json:"models"`
	}
	if len(raw) == 0 || json.Unmarshal(raw, &out) != nil {
		return acpSessionModels{}
	}
	return out.Models
}

// modelMatchKey 把模型 ID 或显示名归一成只含小写字母数字的串，
// 使 gemini-4-carbon-high、Gemini 4 Carbon (High)、gemini4carbonhigh 可比。
func modelMatchKey(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// agyModelTier 取模型 ID 末尾的思考档位（low / medium / high / xhigh），没有返回空。
func agyModelTier(id string) string {
	i := strings.LastIndex(id, "-")
	if i < 0 {
		return ""
	}
	switch t := strings.ToLower(id[i+1:]); t {
	case "low", "medium", "high", "xhigh":
		return t
	}
	return ""
}

func agyModelIDs(ms []acpModel) string {
	ids := make([]string, 0, len(ms))
	for _, m := range ms {
		ids = append(ids, m.ID)
	}
	return strings.Join(ids, "、")
}

// resolveAgyModel 把用户指定的模型（完整 ID、显示名或简写如 carbon、gemini-4-carbon）对到 agy 的可选模型 ID（R-731）。
//   - 与某个模型 ID 或显示名完全一致（忽略大小写和符号）：用它；
//   - 否则取 ID 或显示名包含它的模型：只有一个就用；多个时取与当前默认模型同档位（如 high）的，仍唯一就用；
//   - 对不上或仍有多个：报错并列出可选值。
//
// agy 没返回可选模型（旧版本）时原样返回，交给 session/set_model 判断。
func resolveAgyModel(want string, sm acpSessionModels) (string, error) {
	want = strings.TrimSpace(want)
	if len(sm.Available) == 0 {
		return want, nil
	}
	k := modelMatchKey(want)
	for _, m := range sm.Available {
		if strings.EqualFold(m.ID, want) {
			return m.ID, nil
		}
	}
	for _, m := range sm.Available {
		if k != "" && (modelMatchKey(m.ID) == k || modelMatchKey(m.Name) == k) {
			return m.ID, nil
		}
	}
	var cands []acpModel
	if k != "" {
		for _, m := range sm.Available {
			if strings.Contains(modelMatchKey(m.ID), k) || strings.Contains(modelMatchKey(m.Name), k) {
				cands = append(cands, m)
			}
		}
	}
	if len(cands) == 1 {
		return cands[0].ID, nil
	}
	if len(cands) > 1 {
		if tier := agyModelTier(sm.Current); tier != "" {
			var same []acpModel
			for _, m := range cands {
				if agyModelTier(m.ID) == tier {
					same = append(same, m)
				}
			}
			if len(same) == 1 {
				return same[0].ID, nil
			}
		}
		return "", fmt.Errorf("模型「%s」对应多个，需写完整模型名：%s", want, agyModelIDs(cands))
	}
	return "", fmt.Errorf("Antigravity 不支持模型「%s」，可选：%s", want, agyModelIDs(sm.Available))
}
