package mcpserver

import (
	"encoding/json"
	"fmt"
	"path"
	"strings"
	"unicode/utf8"

	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/summary"
)

// CLI 与 MCP 共用的需求按需只读视图。
const (
	ReqViewStatus = "status"
	ReqViewWork   = "work"

	statusTitleMaxRunes = 60
	workSummaryBudget   = 600 // 非关键摘要合计建议预算（Unicode 字符数）；目标与验收标准原文不受此限
	workMaxReviewsShown = 3   // 需核对的用户修订 / 决策展开条数上限
	workMaxComments     = 2   // 近期相关留言最多摘 2 条
)

// ParseReqView 校验并规范化需求只读视图名；空值或未知值一律报错，绝不回退全量输出。
func ParseReqView(raw string) (string, error) {
	v := strings.TrimSpace(raw)
	switch v {
	case ReqViewStatus, ReqViewWork:
		return v, nil
	case "":
		return "", fmt.Errorf("view 不能为空（可选：status / work）")
	default:
		return "", fmt.Errorf("不支持的 view %q（可选：status / work）", raw)
	}
}

// FormatReqView 将 /agent/requirements/{ref} 原始 JSON 格式化为共享的只读视图（status / work）。
func FormatReqView(raw []byte, view string) (string, error) {
	mode, err := ParseReqView(view)
	if err != nil {
		return "", err
	}
	var v reqView
	if err := json.Unmarshal(raw, &v); err != nil {
		return "", err
	}
	switch mode {
	case ReqViewStatus:
		return v.StatusLine(), nil
	case ReqViewWork:
		return v.Work(), nil
	default:
		return "", fmt.Errorf("不支持的 view %q（可选：status / work）", view)
	}
}

func nextActorZh(actor string) string {
	switch strings.TrimSpace(actor) {
	case "user":
		return "轮到用户"
	case "agent":
		return "轮到会话"
	default:
		return ""
	}
}

func singleLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// clipRunes 折叠空白并按 Unicode 字符数安全截断，返回文本及是否发生省略。
func clipRunes(s string, maxRunes int) (string, bool) {
	clean := singleLine(s)
	if clean == "" {
		return "", false
	}
	if maxRunes <= 0 {
		return "", true
	}
	if utf8.RuneCountInString(clean) <= maxRunes {
		return clean, false
	}
	rs := []rune(clean)
	return string(rs[:maxRunes]) + "…", true
}

type runeBudget struct {
	left int
}

func (b *runeBudget) take(s string, itemCap int) (string, bool) {
	clean := singleLine(s)
	if clean == "" {
		return "", false
	}
	limit := itemCap
	if b.left < limit {
		limit = b.left
	}
	if limit <= 0 {
		return "", true
	}
	out, trunc := clipRunes(clean, limit)
	used := utf8.RuneCountInString(out)
	if trunc && used > 0 {
		used--
	}
	b.left -= used
	if b.left < 0 {
		b.left = 0
	}
	return out, trunc
}

func (f feedbackView) isDecision() bool {
	return f.Kind == "decision" || f.Kind == ""
}

func (f feedbackView) isPendingDecision() bool {
	if !f.isDecision() {
		return false
	}
	if f.Status == "pending" {
		return true
	}
	return f.Status == "" && strings.TrimSpace(f.Answer) == "" && strings.TrimSpace(f.Verdict) == "" && strings.TrimSpace(f.CloseReason) == ""
}

func (f feedbackView) allFiles() []fileView {
	var out []fileView
	out = append(out, f.AnswerFiles...)
	out = append(out, f.ContextFiles...)
	for _, group := range f.OptionFiles {
		out = append(out, group...)
	}
	return out
}

func (f feedbackView) protoCount() int {
	n := len(f.Prototypes)
	for _, group := range f.OptionPrototypes {
		n += len(group)
	}
	return n
}

func isImageFile(f fileView) bool {
	if f.Mime != "" {
		return protocol.IsImage(f.Mime)
	}
	switch strings.ToLower(path.Ext(f.Name)) {
	case ".png", ".jpg", ".jpeg", ".gif", ".webp", ".bmp":
		return true
	}
	return false
}

func fileBrief(f fileView) string {
	name := strings.TrimSpace(f.Name)
	if name == "" {
		name = strings.TrimSpace(f.ID)
	}
	if name == "" {
		name = "未命名附件"
	}
	var meta []string
	if f.Size > 0 {
		meta = append(meta, sizeText(f.Size))
	}
	if isImageFile(f) {
		meta = append(meta, "图片")
	}
	if len(meta) > 0 {
		return name + "（" + strings.Join(meta, "，") + "）"
	}
	return name
}

func (r reqView) pendingDecisionSummary() (total int, codes []string) {
	seen := map[string]bool{}
	unnamed := 0
	for _, f := range r.Feedback {
		if f.isPendingDecision() {
			if c := strings.TrimSpace(f.Code); c != "" {
				if !seen[c] {
					seen[c] = true
					codes = append(codes, c)
				}
			} else {
				unnamed++
			}
		}
	}
	if r.Decisions != nil {
		for _, d := range *r.Decisions {
			if d.Status == "pending" && !d.Voided {
				if c := strings.TrimSpace(d.Code); c != "" {
					if !seen[c] {
						seen[c] = true
						codes = append(codes, c)
					}
				} else {
					unnamed++
				}
			}
		}
	}
	total = len(codes) + unnamed
	if r.PendingDecisions > total {
		total = r.PendingDecisions
	}
	return total, codes
}

// relatedDecisionRefs 从轻量关联索引 r.Decisions 中区分已答复决策与已关闭 / 撤回 / 替代决策，
// 跳过已在 Feedback 中出现过的决策编号。known=false 表示旧版 Hub 未返回 decisions 字段。
func (r reqView) relatedDecisionRefs() (known bool, answeredCodes []string, closedLabels []string) {
	if r.Decisions == nil {
		return false, nil, nil
	}
	inFeedback := map[string]bool{}
	for _, f := range r.Feedback {
		if f.isDecision() {
			if c := strings.TrimSpace(f.Code); c != "" {
				inFeedback[c] = true
			}
		}
	}
	for _, d := range *r.Decisions {
		c := strings.TrimSpace(d.Code)
		if c == "" || inFeedback[c] {
			continue
		}
		switch {
		case d.Status == "pending" && !d.Voided:
			// 已在 pendingDecisionSummary 中展示
		case d.Status == "closed" || d.Voided:
			label := c
			if rep := strings.TrimSpace(d.ReplacedBy); rep != "" {
				label += "（已由 " + rep + " 替代）"
			} else if d.Voided {
				label += "（已作废）"
			}
			closedLabels = append(closedLabels, label)
		case d.Status == "answered" || d.Status == "delivered":
			answeredCodes = append(answeredCodes, c)
		}
	}
	return true, answeredCodes, closedLabels
}

// StatusLine 是 status 视图：严格一行，仅含编号、标题、状态、当前轮到谁、受阻对象或待决数量（有记录才显示）。
func (r reqView) StatusLine() string {
	head := strings.TrimSpace(r.Code)
	if title, _ := clipRunes(r.Title, statusTitleMaxRunes); title != "" {
		head += "「" + title + "」"
	} else if head != "" {
		head += " "
	}
	var parts []string
	if r.Status != "" {
		parts = append(parts, zh(r.Status))
	}
	if actor := nextActorZh(r.NextActor); actor != "" {
		parts = append(parts, actor)
	}
	if blocked := singleLine(r.BlockedOn); blocked != "" {
		parts = append(parts, "等待 "+blocked)
	}
	if pending, _ := r.pendingDecisionSummary(); pending > 0 {
		parts = append(parts, fmt.Sprintf("%d 个待决", pending))
	}
	return strings.TrimSpace(head + strings.Join(parts, " · "))
}

// Work 是 work 视图：完整保留目标与验收标准原文，呈现受阻项、可用文档引用、需核对的用户修订 / 决策 / 附件与至多 2 条近期留言。
func (r reqView) Work() string {
	var b strings.Builder

	// 1. 精简头行
	head := strings.TrimSpace(r.Code)
	if title := singleLine(r.Title); title != "" {
		head += "「" + title + "」"
	} else if head != "" {
		head += " "
	}
	var headParts []string
	if r.Status != "" {
		headParts = append(headParts, zh(r.Status))
	}
	if r.Priority != "" {
		headParts = append(headParts, r.Priority)
	}
	if r.Kind == "design" {
		headParts = append(headParts, "设计")
	}
	if actor := nextActorZh(r.NextActor); actor != "" {
		headParts = append(headParts, actor)
	}
	b.WriteString(strings.TrimSpace(head+strings.Join(headParts, " · ")) + "\n")

	// 2. 项目与阶段（有记录才显示）
	var loc []string
	if p := singleLine(r.ProjectName); p != "" {
		loc = append(loc, "项目："+p)
	}
	if r.PlanCode != "" {
		st := fmt.Sprintf("阶段：%s 阶段 %d", r.PlanCode, r.StageSeq)
		if t := singleLine(r.StageTitle); t != "" {
			st += "「" + t + "」"
		}
		if s := stageStatusZh[strings.TrimSpace(r.StageStatus)]; s != "" {
			st += "（" + s + "）"
		}
		loc = append(loc, st)
	}
	if len(loc) > 0 {
		b.WriteString(strings.Join(loc, " · ") + "\n")
	}

	// 3. 明确受阻项与待答复决策
	ref := r.refOrFallback()
	pendingTotal, pendingCodes := r.pendingDecisionSummary()
	decKnown, answeredDecs, closedDecs := r.relatedDecisionRefs()
	var blockers []string
	blockedOn := singleLine(r.BlockedOn)
	blockedReason := singleLine(r.BlockedReason)
	switch {
	case blockedOn != "" && blockedReason != "":
		blockers = append(blockers, fmt.Sprintf("等待 %s（%s）", blockedOn, blockedReason))
	case blockedOn != "":
		blockers = append(blockers, "等待 "+blockedOn)
	case blockedReason != "":
		blockers = append(blockers, blockedReason)
	case r.Status == "blocked":
		blockers = append(blockers, "已标受阻（未填写等待对象）")
	}
	if pendingTotal > 0 {
		switch {
		case pendingTotal == 1 && len(pendingCodes) == 1:
			blockers = append(blockers, fmt.Sprintf("1 个待答复决策（%s；核对用 decision_get / ks decision get %s）", pendingCodes[0], pendingCodes[0]))
		case len(pendingCodes) == pendingTotal && len(pendingCodes) > 0:
			blockers = append(blockers, fmt.Sprintf("%d 个待答复决策（%s；核对用 decision_list(requirement=%q) / ks decision list --req %s）", pendingTotal, joinLimited(pendingCodes, 6), ref, ref))
		case len(pendingCodes) > 0:
			blockers = append(blockers, fmt.Sprintf("%d 个待答复决策（含 %s；明细用 decision_list(requirement=%q) / ks decision list --req %s）", pendingTotal, joinLimited(pendingCodes, 6), ref, ref))
		default:
			blockers = append(blockers, fmt.Sprintf("%d 个待答复决策（本视图未展开明细，用 decision_list(requirement=%q) / ks decision list --req %s 查看）", pendingTotal, ref, ref))
		}
	}
	if len(blockers) > 0 {
		b.WriteString("受阻 / 待决：" + strings.Join(blockers, "；") + "\n")
	}
	if len(answeredDecs) == 1 {
		fmt.Fprintf(&b, "已答复决策（1 条，不含正文）：%s（核对结论用 decision_get / ks decision get %s 或 decision_list(requirement=%q) / ks decision list --req %s）\n", answeredDecs[0], answeredDecs[0], ref, ref)
	} else if len(answeredDecs) > 1 {
		fmt.Fprintf(&b, "已答复决策（%d 条，不含正文）：%s（核对结论用 decision_list(requirement=%q) / ks decision list --req %s）\n", len(answeredDecs), joinLimited(answeredDecs, 6), ref, ref)
	}
	if len(closedDecs) > 0 {
		fmt.Fprintf(&b, "已关闭 / 撤回决策（非当前有效指令，共 %d 条）：%s\n", len(closedDecs), joinLimited(closedDecs, 6))
	}

	// 4. 可用的文档与来源引用（不推断、不虚构编号）
	var refs []string
	if doc := strings.TrimSpace(r.DocLink); doc != "" {
		refs = append(refs, "文档 "+doc)
	}
	if fd := strings.TrimSpace(r.FromDecision); fd != "" {
		refs = append(refs, fmt.Sprintf("来源决策 %s（原文用 decision_get / ks decision get %s）", fd, fd))
	}
	if src := singleLine(r.Source); src != "" {
		refs = append(refs, "来源 "+src)
	}
	if len(refs) > 0 {
		b.WriteString("引用：" + strings.Join(refs, " · ") + "\n")
	}

	// 5. 目标与验收标准原文（完整保留，不受摘要预算截断）
	if d := strings.TrimSpace(r.Detail); d != "" {
		b.WriteString("\n目标与说明：\n" + d + "\n")
	}
	if a := strings.TrimSpace(r.Acceptance); a != "" {
		b.WriteString("\n验收标准：\n" + a + "\n")
	}

	// 6. 非关键摘要区域（共享约 600 字符 Unicode 安全预算）
	budget := &runeBudget{left: workSummaryBudget}
	hasOmitted := false

	// 6a. 按优先级归类反馈：待答决策 / 退回修改意见 > 负责人留言 / 需求修订 > 已答决策 / 访客留言
	var tier1, tier2, tier3 []feedbackView
	var comments []feedbackView
	for _, f := range r.Feedback {
		switch f.Kind {
		case "assign", "queue", "plan", "review_task", "release":
			continue // 历史流转流水省略
		case "comment":
			comments = append(comments, f)
		case "feedback":
			tier1 = append(tier1, f)
		case "decision", "":
			if f.isPendingDecision() {
				tier1 = append(tier1, f)
			} else {
				tier3 = append(tier3, f)
			}
		case "note":
			if f.Guest != nil {
				tier3 = append(tier3, f)
			} else {
				tier2 = append(tier2, f)
			}
		case "edit":
			tier2 = append(tier2, f)
		default:
			tier3 = append(tier3, f)
		}
	}
	ordered := make([]feedbackView, 0, len(tier1)+len(tier2)+len(tier3))
	ordered = append(ordered, tier1...)
	ordered = append(ordered, tier2...)
	ordered = append(ordered, tier3...)

	if len(ordered) > 0 {
		shownCount := min(workMaxReviewsShown, len(ordered))
		unexpanded := ordered[shownCount:]
		headLine := fmt.Sprintf("\n需核对的用户修订与决策（共 %d 条）：\n", len(ordered))
		if len(unexpanded) > 0 {
			hasOmitted = true
			headLine = fmt.Sprintf("\n需核对的用户修订与决策（共 %d 条，先列 %d 条要点；另有 %d 条未展开：%s）：\n",
				len(ordered), shownCount, len(unexpanded), formatCodes(unexpanded, 6))
		}
		b.WriteString(headLine)
		for _, f := range ordered[:shownCount] {
			line, trunc := formatWorkFeedback(f, budget)
			if trunc {
				hasOmitted = true
			}
			b.WriteString("  - " + line + "\n")
		}
	}

	// 6b. 主助理验收建议（仅参考，明确标明非用户原话）
	if a := r.Advice; a != nil {
		v := "建议退回"
		if a.Verdict == "pass" {
			v = "建议通过"
		}
		line := "主助理验收建议（参考，不是用户原话）：" + v
		if a.Reason != "" {
			snip, trunc := budget.take(a.Reason, 80)
			if snip != "" {
				line += "，" + snip
			}
			if trunc {
				hasOmitted = true
				line += "（已省略，完整内容见原需求）"
			}
		}
		b.WriteString("\n" + line + "\n")
	}

	// 6c. 近期相关留言（至多 2 条，保留出处编号，不含会话长 ID）
	if len(comments) > 0 {
		shownCount := min(workMaxComments, len(comments))
		if len(comments) > shownCount {
			hasOmitted = true
			fmt.Fprintf(&b, "\n近期相关留言（共 %d 条，仅摘最新 %d 条；另有 %d 条较早留言未展开）：\n",
				len(comments), shownCount, len(comments)-shownCount)
		} else {
			fmt.Fprintf(&b, "\n近期相关留言（共 %d 条）：\n", len(comments))
		}
		for _, f := range comments[:shownCount] {
			who := roleZh(f.FromRole)
			if f.ByTitle != "" {
				who += "「" + summary.Truncate(singleLine(f.ByTitle), 20) + "」"
			}
			snip, trunc := budget.take(f.Answer, 100)
			var tags []string
			if trunc {
				hasOmitted = true
				if snip == "" {
					snip = "（正文已折叠）"
				}
				tags = append(tags, "已省略")
			}
			if len(f.Blocks) > 0 {
				hasOmitted = true
				tags = append(tags, fmt.Sprintf("含 %d 个表达块", len(f.Blocks)))
			}
			if len(f.AnswerFiles) > 0 {
				hasOmitted = true
				tags = append(tags, fmt.Sprintf("含 %d 个附件", len(f.AnswerFiles)))
			}
			prefix := strings.TrimSpace(strings.TrimSpace(f.Code) + " " + who)
			line := prefix + "：" + snip
			if len(tags) > 0 {
				line += "（" + strings.Join(tags, "；") + "）"
			}
			b.WriteString("  - " + line + "\n")
		}
	}

	// 7. 待核对资料、附件、证据、审查意见与结构化表达块（不下载、不返图、不查提交）
	var checkItems []string
	if len(r.Files) > 0 {
		hasOmitted = true
		names := make([]string, 0, min(5, len(r.Files)))
		for _, f := range r.Files[:min(5, len(r.Files))] {
			names = append(names, fileBrief(f))
		}
		suffix := ""
		if len(r.Files) > 5 {
			suffix = fmt.Sprintf(" 等共 %d 个", len(r.Files))
		}
		checkItems = append(checkItems, fmt.Sprintf("描述附件（%d 个，未下载）：%s%s", len(r.Files), strings.Join(names, "、"), suffix))
	}

	fbFileCount, fbImageCount := 0, 0
	var fbFileCodes []string
	var structuredRefs []string
	for _, f := range r.Feedback {
		if f.Kind == "assign" || f.Kind == "queue" || f.Kind == "plan" || f.Kind == "review_task" || f.Kind == "release" {
			continue
		}
		fs := f.allFiles()
		if len(fs) > 0 {
			fbFileCount += len(fs)
			for _, file := range fs {
				if isImageFile(file) {
					fbImageCount++
				}
			}
			if f.Code != "" {
				fbFileCodes = appendUnique(fbFileCodes, f.Code)
			}
		}
		var parts []string
		if len(f.Points) > 0 {
			parts = append(parts, fmt.Sprintf("%d 个决策点", len(f.Points)))
		}
		if len(f.Blocks) > 0 {
			parts = append(parts, fmt.Sprintf("%d 个表达块", len(f.Blocks)))
		}
		if pc := f.protoCount(); pc > 0 {
			parts = append(parts, fmt.Sprintf("%d 个原型", pc))
		}
		if len(parts) > 0 {
			label := f.Code
			if label == "" {
				label = "关联记录"
			}
			structuredRefs = append(structuredRefs, label+"（"+strings.Join(parts, "、")+"）")
		}
	}
	if fbFileCount > 0 {
		hasOmitted = true
		desc := fmt.Sprintf("意见 / 决策 / 留言附件（%d 个", fbFileCount)
		if fbImageCount > 0 {
			desc += fmt.Sprintf("，含 %d 张图片", fbImageCount)
		}
		desc += "，未下载"
		if len(fbFileCodes) > 0 {
			desc += "；来源：" + joinLimited(fbFileCodes, 6)
		}
		desc += "）"
		checkItems = append(checkItems, desc)
	}

	validEv, voidEv, evFiles, evProtos, evBlocks := 0, 0, 0, 0, 0
	for _, e := range r.Evidence {
		if e.Voided {
			voidEv++
			continue
		}
		validEv++
		evFiles += len(e.Files)
		evProtos += len(e.Prototypes)
		if e.Payload != nil {
			evBlocks += len(e.Payload.Blocks)
		}
	}
	if validEv > 0 || voidEv > 0 {
		hasOmitted = true
		var evMeta []string
		if evFiles > 0 {
			evMeta = append(evMeta, fmt.Sprintf("%d 个附件", evFiles))
		}
		if evProtos > 0 {
			evMeta = append(evMeta, fmt.Sprintf("%d 个原型", evProtos))
		}
		if evBlocks > 0 {
			evMeta = append(evMeta, fmt.Sprintf("%d 个表达块", evBlocks))
		}
		evLine := fmt.Sprintf("已有证据：有效 %d 条", validEv)
		if len(evMeta) > 0 {
			evLine += "（含 " + strings.Join(evMeta, "、") + "）"
		}
		if voidEv > 0 {
			evLine += fmt.Sprintf("，已作废 %d 条", voidEv)
		}
		evLine += "（正文未展开）"
		checkItems = append(checkItems, evLine)
	}

	activeRev, prevRev, revFiles, revBlocks := 0, 0, 0, 0
	var latestRevSummary string
	for _, rv := range r.Reviews {
		if rv.Voided {
			prevRev++
			continue
		}
		activeRev++
		revFiles += len(rv.Files)
		if rv.Payload != nil {
			revBlocks += len(rv.Payload.Blocks)
			if latestRevSummary == "" && rv.Payload.Verdict != "" {
				latestRevSummary = rv.Payload.Verdict
			}
		}
		if latestRevSummary == "" && rv.Summary != "" {
			latestRevSummary = rv.Summary
		}
	}
	if activeRev > 0 || prevRev > 0 {
		hasOmitted = true
		var rvMeta []string
		if revFiles > 0 {
			rvMeta = append(rvMeta, fmt.Sprintf("%d 个附件", revFiles))
		}
		if revBlocks > 0 {
			rvMeta = append(rvMeta, fmt.Sprintf("%d 个表达块", revBlocks))
		}
		rvLine := fmt.Sprintf("审查意见：当前轮 %d 条", activeRev)
		if len(rvMeta) > 0 {
			rvLine += "（含 " + strings.Join(rvMeta, "、") + "）"
		}
		if prevRev > 0 {
			rvLine += fmt.Sprintf("，上一轮 %d 条", prevRev)
		}
		if latestRevSummary != "" {
			if snip, trunc := budget.take(latestRevSummary, 60); snip != "" {
				rvLine += "；最新结论：" + snip
				if trunc {
					rvLine += "（已省略）"
				}
			}
		}
		checkItems = append(checkItems, rvLine)
	}

	if len(structuredRefs) > 0 {
		hasOmitted = true
		checkItems = append(checkItems, "结构化内容未展开："+joinLimited(structuredRefs, 6))
	}

	if len(checkItems) > 0 {
		b.WriteString("\n待核对资料（本视图未下载附件、未返回图片、未查关联提交）：\n")
		for _, item := range checkItems {
			b.WriteString("  - " + item + "\n")
		}
	}

	// 8. 明确可追溯读取指引（简单卡尽量短；独立决策另查，不误导调用者认为 req_get(full=true) 包含全部独立决策）
	hasActiveDecRefs := pendingTotal > 0 || len(answeredDecs) > 0
	hasAnyDecRefs := hasActiveDecRefs || len(closedDecs) > 0
	switch {
	case !hasOmitted && !hasAnyDecRefs && decKnown:
		fmt.Fprintf(&b, "\n完整需求：req_get(%q) / ks req get %s", ref, ref)
	case !hasOmitted && !hasActiveDecRefs:
		fmt.Fprintf(&b, "\n完整需求：req_get(%q) / ks req get %s；独立决策另查 decision_list / ks decision list --req %s", ref, ref, ref)
	case hasOmitted && !hasAnyDecRefs && decKnown:
		fmt.Fprintf(&b, "\n尚有未展开原件，核对修订/附件/视觉验收用 req_get(%q) / ks req get %s（全量加 full=true）", ref, ref)
	default:
		fmt.Fprintf(&b, "\n尚有未展开原件，核对修订/附件/视觉验收用 req_get(%q) / ks req get %s（全量加 full=true）；独立决策另查 decision_list / ks decision list --req %s", ref, ref, ref)
	}

	return strings.TrimRight(b.String(), "\n")
}

func (r reqView) refOrFallback() string {
	if c := strings.TrimSpace(r.Code); c != "" {
		return c
	}
	return "<R-编号>"
}

func formatWorkFeedback(f feedbackView, budget *runeBudget) (string, bool) {
	code := strings.TrimSpace(f.Code)
	prefix := ""
	if code != "" {
		prefix = code + " "
	}
	var tags []string
	truncated := false

	files := f.allFiles()
	if len(files) > 0 {
		tags = append(tags, fmt.Sprintf("含 %d 个附件", len(files)))
	}
	if len(f.Blocks) > 0 {
		tags = append(tags, fmt.Sprintf("含 %d 个表达块", len(f.Blocks)))
	}
	if len(f.Points) > 0 {
		tags = append(tags, fmt.Sprintf("含 %d 个决策点，无法完整转述", len(f.Points)))
	}
	if pc := f.protoCount(); pc > 0 {
		tags = append(tags, fmt.Sprintf("含 %d 个原型", pc))
	}

	var body string
	switch f.Kind {
	case "decision", "":
		q, qTrunc := budget.take(f.Question, 70)
		if qTrunc {
			truncated = true
		}
		if f.isPendingDecision() {
			body = prefix + "待答复决策：" + q
			if code != "" {
				tags = append(tags, "核对原文用 decision_get / ks decision get "+code)
			}
		} else {
			ansRaw := f.Answer
			if ansRaw == "" && f.Verdict != "" {
				ansRaw = f.Verdict
			}
			if ansRaw == "" && f.CloseReason != "" {
				ansRaw = "已关闭：" + f.CloseReason
			}
			ans, aTrunc := budget.take(ansRaw, 60)
			if aTrunc {
				truncated = true
			}
			if f.AnswerReason != "" {
				if rsn, rTrunc := budget.take(f.AnswerReason, 40); rsn != "" {
					ans += "（理由：" + rsn + "）"
					if rTrunc {
						truncated = true
					}
				} else {
					truncated = true
				}
			}
			body = fmt.Sprintf("%s决策：%s → %s", prefix, q, ans)
			if f.ProxyBy != "" {
				tags = append(tags, "主助理代答，非用户本人答复")
			}
			if f.Overturns && f.FromDecision != "" {
				tags = append(tags, "推翻 "+f.FromDecision)
			}
			if code != "" && (len(f.Points) > 0 || len(f.Blocks) > 0 || len(files) > 0 || f.protoCount() > 0 || truncated) {
				tags = append(tags, "核对原文用 decision_get / ks decision get "+code)
			}
		}
	case "feedback":
		snip, sTrunc := budget.take(f.Answer, 120)
		if sTrunc {
			truncated = true
		}
		if snip == "" {
			snip = "（内容已折叠）"
		}
		body = prefix + "退回修改意见：" + snip
		if strings.TrimSpace(f.Context) != "" {
			tags = append(tags, "附主助理验收建议，非用户原话")
		}
	case "note":
		if f.Guest != nil {
			snip, sTrunc := budget.take(f.Answer, 100)
			if sTrunc {
				truncated = true
			}
			if snip == "" {
				snip = "（内容已折叠）"
			}
			body = fmt.Sprintf("%s访客留言（%s，外部意见，非负责人直接指令）：%s", prefix, f.Guest.source(), snip)
			if strings.TrimSpace(f.Guest.Original) != "" || strings.TrimSpace(f.Guest.Addend) != "" {
				truncated = true
				tags = append(tags, "含访客原话 / 用户附言，完整内容见原需求")
			}
		} else {
			snip, sTrunc := budget.take(f.Answer, 120)
			if sTrunc {
				truncated = true
			}
			if snip == "" {
				snip = "（内容已折叠）"
			}
			body = prefix + "用户留言：" + snip
		}
	case "edit":
		snip, sTrunc := budget.take(f.Answer, 100)
		if sTrunc {
			truncated = true
		}
		if snip == "" {
			snip = "（修订内容已折叠）"
		}
		body = fmt.Sprintf("%s需求修订（%s）：%s", prefix, roleZh(f.Context), snip)
		if f.FromDecision != "" {
			tags = append(tags, "依据 "+f.FromDecision)
		}
	default:
		label := fbLabel[f.Kind]
		if label == "" {
			label = f.Kind
		}
		snip, sTrunc := budget.take(f.Answer, 100)
		if sTrunc {
			truncated = true
		}
		body = fmt.Sprintf("%s%s：%s", prefix, label, snip)
	}

	if truncated {
		tags = append(tags, "已省略，完整内容见原需求")
	}
	if len(tags) > 0 {
		body += "（" + strings.Join(tags, "；") + "）"
	}
	return body, truncated
}

func formatCodes(items []feedbackView, limit int) string {
	var codes []string
	unnamed := 0
	for _, it := range items {
		if c := strings.TrimSpace(it.Code); c != "" {
			codes = append(codes, c)
		} else {
			unnamed++
		}
	}
	if len(codes) == 0 {
		return fmt.Sprintf("共 %d 条，详见完整需求", len(items))
	}
	s := joinLimited(codes, limit)
	if unnamed > 0 {
		s += fmt.Sprintf(" 等（含 %d 条无编号记录）", unnamed)
	}
	return s
}

func joinLimited(xs []string, limit int) string {
	if len(xs) <= limit {
		return strings.Join(xs, "、")
	}
	return fmt.Sprintf("%s 等共 %d 项", strings.Join(xs[:limit], "、"), len(xs))
}

func appendUnique(xs []string, v string) []string {
	for _, x := range xs {
		if x == v {
			return xs
		}
	}
	return append(xs, v)
}
