package hub

import (
	"sort"

	"github.com/NekroAI/kitestring/internal/store"
)

// 子任务统计（R-649）：按派发会话的身份 × 实际模型汇总子任务，列出每个子任务是谁派的、用了什么模型、有没有选模型、
// 任务说明第一行写的档位与理由、跑了多久、用了多少；另按身份 × 模型汇总主会话（含 agy 主线）。
// 口径跟随用量页的全部筛选（时间、设备、工具、模型、身份、范围）；子任务的模型取它用量最多的那个。
// 身份取派发会话现在的身份；会话结束或被接任后身份会清掉，这时用记录里它最后一次带的身份（见 store.usageLastRoles）。
// 拿不到的（没有派发信息、名单里没有、还没结束）字段留空，页面显示淡色「-」，不推测。

const usageMaxSubagents = 500

type UsageSubagentRow struct {
	SessionKey    string   `json:"session_key"`
	SessionTitle  string   `json:"session_title"`
	Tool          string   `json:"tool"`
	DeviceName    string   `json:"device_name,omitempty"`
	Role          string   `json:"role,omitempty"`
	RoleLabel     string   `json:"role_label,omitempty"`
	AgentID       string   `json:"agent_id"`
	Label         string   `json:"label,omitempty" doc:"任务名；空表示没有记录"`
	AgentType     string   `json:"agent_type,omitempty"`
	Model         string   `json:"model" doc:"实际用的模型（用量最多的）"`
	Models        []string `json:"models"`
	Pick          string   `json:"pick" enum:",set,inherit" doc:"set 指定了模型 / inherit 没指定（跟主会话同一模型）/ 空 没有记录"`
	PickModel     string   `json:"pick_model,omitempty" doc:"指定的模型"`
	Tier          string   `json:"tier,omitempty" doc:"任务说明第一行写的档位；空表示没有记录"`
	Reason        string   `json:"reason,omitempty" doc:"任务说明第一行写的理由；空表示没有记录"`
	StartedMs     int64    `json:"started_ms,omitempty"`
	DurationMs    *int64   `json:"duration_ms,omitempty" doc:"时长；没有起止记录时为空"`
	Running       bool     `json:"running" doc:"名单里有开始、还没有结束记录"`
	FreshTokens   int64    `json:"fresh_tokens"`
	TotalTokens   int64    `json:"total_tokens"`
	Requests      int      `json:"requests"`
	EstimatedCost *float64 `json:"estimated_cost,omitempty"`
	Priced        bool     `json:"priced"`
	HasUnpriced   bool     `json:"has_unpriced"`
}

type UsageSubagentGroup struct {
	Key           string   `json:"key"`
	Role          string   `json:"role,omitempty"`
	RoleLabel     string   `json:"role_label"`
	Model         string   `json:"model"`
	Count         int      `json:"count"`
	PickSet       int      `json:"pick_set" doc:"指定了模型的个数"`
	PickInherit   int      `json:"pick_inherit" doc:"没指定模型的个数"`
	PickUnknown   int      `json:"pick_unknown" doc:"没有选型记录的个数"`
	AvgDurationMs *int64   `json:"avg_duration_ms,omitempty" doc:"有起止记录的子任务的平均时长"`
	DurationCount int      `json:"duration_count"`
	FreshTokens   int64    `json:"fresh_tokens"`
	TotalTokens   int64    `json:"total_tokens"`
	Requests      int      `json:"requests"`
	EstimatedCost *float64 `json:"estimated_cost,omitempty"`
	Priced        bool     `json:"priced"`
	HasUnpriced   bool     `json:"has_unpriced"`
}

type UsageMainModelRow struct {
	Key           string   `json:"key"`
	Role          string   `json:"role,omitempty"`
	RoleLabel     string   `json:"role_label"`
	Model         string   `json:"model"`
	Tools         []string `json:"tools"`
	Sessions      int      `json:"sessions"`
	FreshTokens   int64    `json:"fresh_tokens"`
	TotalTokens   int64    `json:"total_tokens"`
	Requests      int      `json:"requests"`
	EstimatedCost *float64 `json:"estimated_cost,omitempty"`
	Priced        bool     `json:"priced"`
	HasUnpriced   bool     `json:"has_unpriced"`
}

type UsageSubagents struct {
	Groups     []UsageSubagentGroup `json:"groups"`
	Items      []UsageSubagentRow   `json:"items"`
	ItemsTotal int                  `json:"items_total"`
	MainModels []UsageMainModelRow  `json:"main_models"`
}

type usageTokAcc struct {
	fresh, total int64
	reqs         int
	cost         float64
	priced       bool
	unpriced     bool
}

func (a *usageTokAcc) add(r store.UsageHourRow, priced bool, cost float64) {
	fresh := r.In + r.CW + r.Out
	a.fresh += fresh
	a.total += fresh + r.CR
	a.reqs += r.N
	if priced {
		a.cost += cost
		a.priced = true
	} else if fresh+r.CR > 0 {
		a.unpriced = true
	}
}

func (a *usageTokAcc) costPtr() *float64 {
	if !a.priced {
		return nil
	}
	return ptrFloat(a.cost)
}

type subAgentAcc struct {
	meta     resolvedRowMeta
	agentID  string
	tok      usageTokAcc
	modelTok map[string]int64
}

type mainModelAcc struct {
	roleKey, roleLabel, model string
	tok                       usageTokAcc
	sessions                  map[string]bool
	tools                     map[string]bool
}

type subagentStats struct {
	agents map[string]*subAgentAcc
	mains  map[string]*mainModelAcc
}

func newSubagentStats() *subagentStats {
	return &subagentStats{agents: map[string]*subAgentAcc{}, mains: map[string]*mainModelAcc{}}
}

// dispatchRole 是统计用的身份：会话现在的身份；现在没有（结束或被接任后会清掉）时用记录里最后一次带的身份。
func dispatchRole(snap *store.UsageSnapshot, meta resolvedRowMeta) resolvedRowMeta {
	if meta.roleKey != usageNoneKey {
		return meta
	}
	if s, ok := snap.Sessions[meta.sessionKey]; ok && s.LastRole != "" {
		meta.roleKey, meta.roleLabel = resolveRoleInfo(s.LastRole)
	}
	return meta
}

// add 记一行已通过筛选的小时用量。
func (s *subagentStats) add(snap *store.UsageSnapshot, meta resolvedRowMeta, r store.UsageHourRow, modelKey string, priced bool, cost float64) {
	meta = dispatchRole(snap, meta)
	if r.AgentID == "" {
		k := meta.roleKey + "|" + modelKey
		m := s.mains[k]
		if m == nil {
			m = &mainModelAcc{roleKey: meta.roleKey, roleLabel: meta.roleLabel, model: modelKey, sessions: map[string]bool{}, tools: map[string]bool{}}
			s.mains[k] = m
		}
		m.tok.add(r, priced, cost)
		m.sessions[r.SessionKey] = true
		m.tools[meta.tool] = true
		return
	}
	k := store.UsageAgentKey(r.SessionKey, r.AgentID)
	a := s.agents[k]
	if a == nil {
		a = &subAgentAcc{meta: meta, agentID: r.AgentID, modelTok: map[string]int64{}}
		s.agents[k] = a
	}
	a.tok.add(r, priced, cost)
	a.modelTok[modelKey] += r.In + r.CW + r.Out + r.CR
}

func costDesc(ci, cj *float64, ti, tj int64) (less, decided bool) {
	vi, vj := -1.0, -1.0
	if ci != nil {
		vi = *ci
	}
	if cj != nil {
		vj = *cj
	}
	if vi != vj {
		return vi > vj, true
	}
	if ti != tj {
		return ti > tj, true
	}
	return false, false
}

func (s *subagentStats) build(snap *store.UsageSnapshot) UsageSubagents {
	out := UsageSubagents{Groups: []UsageSubagentGroup{}, Items: []UsageSubagentRow{}, MainModels: []UsageMainModelRow{}}
	type groupAcc struct {
		g      UsageSubagentGroup
		tok    usageTokAcc
		durSum int64
	}
	groups := map[string]*groupAcc{}
	for k, a := range s.agents {
		ms := make([]string, 0, len(a.modelTok))
		for m := range a.modelTok {
			ms = append(ms, m)
		}
		sort.Slice(ms, func(i, j int) bool {
			if a.modelTok[ms[i]] != a.modelTok[ms[j]] {
				return a.modelTok[ms[i]] > a.modelTok[ms[j]]
			}
			return ms[i] < ms[j]
		})
		model := ""
		if len(ms) > 0 {
			model = ms[0]
		}
		role := zeroNone(a.meta.roleKey)
		row := UsageSubagentRow{
			SessionKey:    a.meta.sessionKey,
			SessionTitle:  a.meta.sessionTitle,
			Tool:          a.meta.tool,
			DeviceName:    a.meta.deviceName,
			Role:          role,
			RoleLabel:     a.meta.roleLabel,
			AgentID:       a.agentID,
			Model:         model,
			Models:        ms,
			FreshTokens:   a.tok.fresh,
			TotalTokens:   a.tok.total,
			Requests:      a.tok.reqs,
			EstimatedCost: a.tok.costPtr(),
			Priced:        a.tok.priced,
			HasUnpriced:   a.tok.unpriced,
		}
		if info, ok := snap.Agents[k]; ok {
			row.Label, row.AgentType = info.Label, info.Type
			row.Pick, row.PickModel, row.Tier, row.Reason = info.Pick, info.PickModel, info.Tier, info.Reason
			if info.HasLane {
				row.StartedMs = info.StartedMs
				if info.EndedMs != nil {
					d := *info.EndedMs - info.StartedMs
					if d < 0 {
						d = 0
					}
					row.DurationMs = &d
				} else {
					row.Running = true
				}
			}
		}
		out.Items = append(out.Items, row)

		gk := a.meta.roleKey + "|" + model
		g := groups[gk]
		if g == nil {
			g = &groupAcc{g: UsageSubagentGroup{Key: gk, Role: role, RoleLabel: a.meta.roleLabel, Model: model}}
			groups[gk] = g
		}
		g.g.Count++
		switch row.Pick {
		case "set":
			g.g.PickSet++
		case "inherit":
			g.g.PickInherit++
		default:
			g.g.PickUnknown++
		}
		if row.DurationMs != nil {
			g.durSum += *row.DurationMs
			g.g.DurationCount++
		}
		g.tok.fresh += a.tok.fresh
		g.tok.total += a.tok.total
		g.tok.reqs += a.tok.reqs
		g.tok.cost += a.tok.cost
		g.tok.priced = g.tok.priced || a.tok.priced
		g.tok.unpriced = g.tok.unpriced || a.tok.unpriced
	}
	for _, g := range groups {
		gg := g.g
		gg.FreshTokens, gg.TotalTokens, gg.Requests = g.tok.fresh, g.tok.total, g.tok.reqs
		gg.EstimatedCost, gg.Priced, gg.HasUnpriced = g.tok.costPtr(), g.tok.priced, g.tok.unpriced
		if gg.DurationCount > 0 {
			avg := g.durSum / int64(gg.DurationCount)
			gg.AvgDurationMs = &avg
		}
		out.Groups = append(out.Groups, gg)
	}
	sort.Slice(out.Groups, func(i, j int) bool {
		if l, ok := costDesc(out.Groups[i].EstimatedCost, out.Groups[j].EstimatedCost, out.Groups[i].FreshTokens, out.Groups[j].FreshTokens); ok {
			return l
		}
		return out.Groups[i].Key < out.Groups[j].Key
	})
	sort.Slice(out.Items, func(i, j int) bool {
		if l, ok := costDesc(out.Items[i].EstimatedCost, out.Items[j].EstimatedCost, out.Items[i].TotalTokens, out.Items[j].TotalTokens); ok {
			return l
		}
		if out.Items[i].SessionKey != out.Items[j].SessionKey {
			return out.Items[i].SessionKey < out.Items[j].SessionKey
		}
		return out.Items[i].AgentID < out.Items[j].AgentID
	})
	out.ItemsTotal = len(out.Items)
	if len(out.Items) > usageMaxSubagents {
		out.Items = out.Items[:usageMaxSubagents]
	}
	for k, m := range s.mains {
		tools := make([]string, 0, len(m.tools))
		for t := range m.tools {
			tools = append(tools, t)
		}
		sort.Strings(tools)
		out.MainModels = append(out.MainModels, UsageMainModelRow{
			Key:           k,
			Role:          zeroNone(m.roleKey),
			RoleLabel:     m.roleLabel,
			Model:         m.model,
			Tools:         tools,
			Sessions:      len(m.sessions),
			FreshTokens:   m.tok.fresh,
			TotalTokens:   m.tok.total,
			Requests:      m.tok.reqs,
			EstimatedCost: m.tok.costPtr(),
			Priced:        m.tok.priced,
			HasUnpriced:   m.tok.unpriced,
		})
	}
	sort.Slice(out.MainModels, func(i, j int) bool {
		if l, ok := costDesc(out.MainModels[i].EstimatedCost, out.MainModels[j].EstimatedCost, out.MainModels[i].FreshTokens, out.MainModels[j].FreshTokens); ok {
			return l
		}
		return out.MainModels[i].Key < out.MainModels[j].Key
	})
	return out
}
