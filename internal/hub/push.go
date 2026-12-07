package hub

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"

	webpush "github.com/SherClockHolmes/webpush-go"

	"github.com/NekroAI/kitestring/internal/notify"
	"github.com/NekroAI/kitestring/internal/store"
)

// 系统推送（R-49 / R-647）：装到主屏的 PWA / 桌面浏览器直接收系统通知，和 Bark、企业微信并存。
// Hub 首次需要时生成一对 VAPID 密钥存在本机设置里；推送按条目设置 tag（如 D-123 / R-647），
// 条目处理后：
// - 非 Apple 推送订阅（Android / 桌面 Chrome 等）直接收到一条 type="dismiss" 的清除推送，静默关掉对应通知；
// - Apple 推送订阅（web.push.apple.com，含 iPhone / iPad / Safari）绝不发静默清除推送，避免掉订阅，
//   改由下一次正常可见推送携带 dismiss 列表顺带清旧通知（D-11664），以及打开纸鸢时按 /api/push/active 对账清理。

const (
	settingVAPIDPublic  = "vapid_public"
	settingVAPIDPrivate = "vapid_private"

	pushDismissMaxTags = 64
	pushDismissTTL     = 24 * time.Hour
	pushSentMaxTags    = 512
	pushSentTTL        = 7 * 24 * time.Hour
)

type dismissedPushTag struct {
	tag string
	at  time.Time
}

var vapidMu sync.Mutex

// pushClient 发推送用的 HTTP 客户端（测试时换成信任本地证书的）。
var pushClient webpush.HTTPClient = http.DefaultClient

// SetPushClient 替换发推送用的 HTTP 客户端（测试用）。
func SetPushClient(c webpush.HTTPClient) { pushClient = c }

// 按条目构造 Web Push 通知 tag（R-647）。
func pushTagDecision(code string) string        { return strings.TrimSpace(code) }
func pushTagRequirement(code string) string     { return strings.TrimSpace(code) }
func pushTagPlan(code string) string            { return strings.TrimSpace(code) }
func pushTagStage(code string, seq int) string  { return fmt.Sprintf("%s:S%d", strings.TrimSpace(code), seq) }
func pushTagAlert(id string) string             { return "alert:" + strings.TrimSpace(id) }
func pushTagNoOwner(code string) string         { return "noowner:" + strings.TrimSpace(code) }
func pushTagUnstarted(code string) string       { return "unstarted:" + strings.TrimSpace(code) }
func pushTagSession(key, event string) string   { return "session:" + strings.TrimSpace(key) + ":" + strings.TrimSpace(event) }
func pushTagNeedDevs(projectID string) string   { return "need:" + strings.TrimSpace(projectID) }
func pushTagDeviceLost(deviceID string) string  { return "device_lost:" + strings.TrimSpace(deviceID) }

// isApplePushSub 判断订阅是否走 Apple Web Push（iOS / iPadOS 主屏 PWA 或 macOS Safari）。
// Apple 要求每条 push 都显示通知，否则可能取消订阅，因此绝不向其发送无通知展示的 dismiss 推送（R-647）。
func isApplePushSub(s store.PushSub) bool {
	if u, err := url.Parse(strings.TrimSpace(s.Endpoint)); err == nil {
		host := strings.ToLower(u.Hostname())
		if host == "web.push.apple.com" || strings.HasSuffix(host, ".push.apple.com") {
			return true
		}
	}
	name := strings.ToLower(s.Name)
	return strings.Contains(name, "iphone") || strings.Contains(name, "ipad") || strings.Contains(name, "ipod")
}

// vapidKeys 返回 VAPID 密钥对，没有就生成。
func (h *Hub) vapidKeys(ctx context.Context) (pub, priv string, err error) {
	vapidMu.Lock()
	defer vapidMu.Unlock()
	if pub, err = h.store.GetSetting(ctx, settingVAPIDPublic); err != nil {
		return
	}
	if priv, err = h.store.GetSetting(ctx, settingVAPIDPrivate); err != nil {
		return
	}
	if pub != "" && priv != "" {
		return
	}
	if priv, pub, err = webpush.GenerateVAPIDKeys(); err != nil {
		return
	}
	if err = h.store.SetSetting(ctx, settingVAPIDPrivate, priv); err != nil {
		return
	}
	err = h.store.SetSetting(ctx, settingVAPIDPublic, pub)
	return
}

type pushPayload struct {
	Type    string   `json:"type,omitempty"`
	Title   string   `json:"title,omitempty"`
	Body    string   `json:"body,omitempty"`
	URL     string   `json:"url,omitempty"` // 站内路径，点通知打开
	Tag     string   `json:"tag,omitempty"`
	Dismiss []string `json:"dismiss,omitempty"` // 随新可见推送顺带关掉的已处理旧通知（iOS 与各平台通用，D-11664）
	Tags    []string `json:"tags,omitempty"`    // type="dismiss" 时要关掉的通知 tag
}

func pushTagOf(m notify.Message) string {
	if t := strings.TrimSpace(m.Tag); t != "" {
		return t
	}
	return m.Event
}

// pushBody 是系统推送的内容；已知凭据值隐去（R-295）。
func (h *Hub) pushBody(m notify.Message, path string) []byte {
	return h.pushBodyWithDismiss(m, path, nil)
}

func (h *Hub) pushBodyWithDismiss(m notify.Message, path string, dismiss []string) []byte {
	body, _ := json.Marshal(pushPayload{
		Title:   h.redactText(m.Title, nil),
		Body:    h.redactText(m.Body, nil),
		URL:     path,
		Tag:     pushTagOf(m),
		Dismiss: dismiss,
	})
	return body
}

func pushDismissBody(tags []string) []byte {
	body, _ := json.Marshal(pushPayload{Type: "dismiss", Tags: tags})
	return body
}

// recordPushDismissed 记录近期已处理的 tag，并返回本次新加入的 tag（已记录过的不重复推清除）。
func (h *Hub) recordPushDismissed(tags []string) []string {
	now := time.Now()
	cutoff := now.Add(-pushDismissTTL)
	seen := make(map[string]bool, len(tags))
	add := make([]string, 0, len(tags))
	for _, t := range tags {
		t = strings.TrimSpace(t)
		if t == "" || seen[t] {
			continue
		}
		seen[t] = true
		add = append(add, t)
	}
	if len(add) == 0 {
		return nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	already := make(map[string]bool, len(h.pushDismissed))
	kept := make([]dismissedPushTag, 0, len(h.pushDismissed)+len(add))
	for _, item := range h.pushDismissed {
		if item.at.Before(cutoff) {
			continue
		}
		if seen[item.tag] {
			already[item.tag] = true
			continue
		}
		kept = append(kept, item)
	}
	fresh := make([]string, 0, len(add))
	for _, t := range add {
		kept = append(kept, dismissedPushTag{tag: t, at: now})
		if !already[t] {
			fresh = append(fresh, t)
		}
	}
	if len(kept) > pushDismissMaxTags {
		kept = kept[len(kept)-pushDismissMaxTags:]
	}
	h.pushDismissed = kept
	return fresh
}

func (h *Hub) clearPushDismissed(tag string) {
	tag = strings.TrimSpace(tag)
	if tag == "" {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.pushDismissed) == 0 {
		return
	}
	out := h.pushDismissed[:0]
	for _, item := range h.pushDismissed {
		if item.tag != tag {
			out = append(out, item)
		}
	}
	h.pushDismissed = out
}

func (h *Hub) recentPushDismissed(exclude string) []string {
	cutoff := time.Now().Add(-pushDismissTTL)
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.pushDismissed) == 0 {
		return nil
	}
	out := make([]string, 0, len(h.pushDismissed))
	for _, item := range h.pushDismissed {
		if item.at.Before(cutoff) || item.tag == exclude {
			continue
		}
		out = append(out, item.tag)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func (h *Hub) sendPushPayload(ctx context.Context, body []byte, subs []store.PushSub, only string, urgency webpush.Urgency) (sent int, firstErr error) {
	if len(subs) == 0 {
		return 0, nil
	}
	pub, priv, err := h.vapidKeys(ctx)
	if err != nil {
		return 0, err
	}
	for _, s := range subs {
		if only != "" && s.ID != only && s.Endpoint != only {
			continue
		}
		contact := s.Origin
		if !strings.HasPrefix(contact, "https://") {
			contact = "mailto:noreply@kitestring.invalid"
		}
		resp, err := webpush.SendNotificationWithContext(ctx, body, &webpush.Subscription{Endpoint: s.Endpoint, Keys: webpush.Keys{P256dh: s.P256dh, Auth: s.Auth}}, &webpush.Options{
			HTTPClient: pushClient, Subscriber: contact, VAPIDPublicKey: pub, VAPIDPrivateKey: priv, TTL: 3600, Urgency: urgency,
		})
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		resp.Body.Close()
		switch {
		case resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusGone:
			_ = h.store.DeletePushSub(ctx, s.ID)
			h.broker.publish("settings")
		case resp.StatusCode/100 == 2:
			sent++
			_ = h.store.TouchPushSub(ctx, s.ID)
		default:
			h.log.Warn("系统推送失败", "status", resp.StatusCode, "body", string(msg))
		}
	}
	return sent, firstErr
}

func (h *Hub) markPushSent(tag string) {
	tag = strings.TrimSpace(tag)
	if tag == "" {
		return
	}
	now := time.Now()
	cutoff := now.Add(-pushSentTTL)
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.pushSent == nil {
		h.pushSent = map[string]time.Time{}
	}
	h.pushSent[tag] = now
	if len(h.pushSent) > pushSentMaxTags {
		for k, t := range h.pushSent {
			if t.Before(cutoff) {
				delete(h.pushSent, k)
			}
		}
	}
}

// takePushSent 筛出并消费其中确实向 Web Push 发过可见通知的标签，避免给未推送过的条目（如离开期间被压住或代答窗口内的决策）发静默清除推。
func (h *Hub) takePushSent(tags []string) []string {
	cutoff := time.Now().Add(-pushSentTTL)
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.pushSent) == 0 {
		return nil
	}
	out := make([]string, 0, len(tags))
	for _, t := range tags {
		if at, ok := h.pushSent[t]; ok {
			delete(h.pushSent, t)
			if !at.Before(cutoff) {
				out = append(out, t)
			}
		}
	}
	return out
}

// sendPush 把通知推给所有订阅了的浏览器；推送服务说订阅已失效（404 / 410）时删掉它。
func (h *Hub) sendPush(ctx context.Context, m notify.Message, path string, only string) (sent int, firstErr error) {
	subs, err := h.store.ListPushSubs(ctx)
	if err != nil || len(subs) == 0 {
		return 0, err
	}
	tag := pushTagOf(m)
	var dismiss []string
	if m.Event != "test" {
		h.clearPushDismissed(tag)
		dismiss = h.recentPushDismissed(tag)
	}
	body := h.pushBodyWithDismiss(m, path, dismiss)
	sent, firstErr = h.sendPushPayload(ctx, body, subs, only, webpush.UrgencyHigh)
	if sent > 0 && m.Event != "test" {
		h.markPushSent(tag)
	}
	return sent, firstErr
}

// dismissPush 在条目已处理后记录清除标签，并向非 Apple 推送订阅发送静默清除推送（R-647）。
// 仅对确实发过可见 Web Push 的条目发静默清除推，避免在勿扰/离开或未推送场景下发出多余推送；
// Apple 订阅（iOS / Safari）跳过静默推送，等下次打开纸鸢或下条新推送到达时顺带清除。
func (h *Hub) dismissPush(projectID, event string, tags ...string) {
	seen := make(map[string]bool, len(tags))
	clean := make([]string, 0, len(tags))
	for _, t := range tags {
		t = strings.TrimSpace(t)
		if t == "" || seen[t] {
			continue
		}
		seen[t] = true
		clean = append(clean, t)
	}
	if len(clean) == 0 {
		return
	}
	fresh := h.recordPushDismissed(clean)
	if len(fresh) == 0 {
		return
	}
	toSend := h.takePushSent(fresh)
	if len(toSend) == 0 {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		subs, err := h.store.ListPushSubs(ctx)
		if err != nil || len(subs) == 0 {
			return
		}
		targets := make([]store.PushSub, 0, len(subs))
		for _, s := range subs {
			if !isApplePushSub(s) {
				targets = append(targets, s)
			}
		}
		if len(targets) == 0 {
			return
		}
		if event != "" {
			s, err := h.Settings(ctx)
			if err != nil {
				return
			}
			cfg := s.NotifyDefault
			if projectID != "" {
				if w, err := h.store.WorkspaceForProject(ctx, projectID); err == nil && notify.HasChannel(w.Notify) {
					cfg = w.Notify
				}
			}
			if !pushWants(cfg, event) {
				return
			}
		}
		if _, err := h.sendPushPayload(ctx, pushDismissBody(toSend), targets, "", webpush.UrgencyNormal); err != nil {
			h.log.Warn("推送通知清除失败", "tags", toSend, "err", err)
		}
	}()
}

// activePushTags 返回当前所有尚未处理的受管推送条目标签（供网页打开或前台恢复时与系统通知栏对账，R-647）。
func (h *Hub) activePushTags(ctx context.Context) ([]string, error) {
	set := map[string]bool{}
	add := func(t string) {
		if t = strings.TrimSpace(t); t != "" {
			set[t] = true
		}
	}

	decs, err := h.store.ListDecisions(ctx, []string{store.DecPending}, 1000)
	if err != nil {
		return nil, err
	}
	for _, d := range decs {
		if d.Kind == store.KindDecision {
			add(pushTagDecision(d.Code))
		}
	}

	reviewReqs, err := h.store.ListRequirements(ctx, "", []string{store.ReqReview})
	if err != nil {
		return nil, err
	}
	for _, r := range reviewReqs {
		add(pushTagRequirement(r.Code))
	}

	inProgReqs, err := h.store.ListRequirements(ctx, "", []string{store.ReqInProgress})
	if err != nil {
		return nil, err
	}
	for _, r := range inProgReqs {
		if r.NoOwnerOverdueAt != nil {
			add(pushTagNoOwner(r.Code))
		}
	}

	readyReqs, err := h.store.ListRequirements(ctx, "", []string{store.ReqReady})
	if err != nil {
		return nil, err
	}
	for _, r := range readyReqs {
		if r.OfferOverdueAt != nil {
			add(pushTagUnstarted(r.Code))
		}
	}

	drafts, err := h.draftPushTags(ctx) // 会话记的草稿（R-668）
	if err != nil {
		return nil, err
	}
	for t := range drafts {
		add(t)
	}

	plans, err := h.store.ListPlans(ctx, "")
	if err != nil {
		return nil, err
	}
	for _, p := range plans {
		if p.Status == store.PlanDraft && p.CreatedBy == "agent" && !p.Returned {
			add(pushTagPlan(p.Code))
		}
		for _, st := range p.Stages {
			if st.Status == store.StageReview {
				add(pushTagStage(p.Code, st.Seq))
			}
		}
	}

	alerts, err := h.store.ListActiveAlerts(ctx)
	if err != nil {
		return nil, err
	}
	for _, a := range alerts {
		add(pushTagAlert(a.ID))
	}

	sessions, err := h.store.ListSessions(ctx, recentWindow, false)
	if err != nil {
		return nil, err
	}
	for _, x := range sessions {
		if x.EndedAt != nil || x.State == store.StateEnded || x.State == store.StateLost {
			continue
		}
		switch x.State {
		case store.StateWaitApproval:
			add(pushTagSession(x.Key, notify.EventWaitingApproval))
		case store.StateWaitReply:
			add(pushTagSession(x.Key, notify.EventWaitingReply))
		}
	}

	projects, err := h.store.ListProjects(ctx)
	if err != nil {
		return nil, err
	}
	for _, p := range projects {
		if p.NeedDevs > 0 {
			add(pushTagNeedDevs(p.ID))
		}
	}

	devices, err := h.store.ListDevices(ctx)
	if err != nil {
		return nil, err
	}
	for _, dev := range devices {
		if !dev.Online {
			add(pushTagDeviceLost(dev.ID))
		}
	}

	out := make([]string, 0, len(set))
	for t := range set {
		out = append(out, t)
	}
	sort.Strings(out)
	return out, nil
}

// pushWants：推送沿用通知的事件规则（工作空间配了渠道时用它的，否则用默认的）。
func pushWants(cfg store.NotifyConfig, event string) bool { return notify.Wants(cfg, event) }
