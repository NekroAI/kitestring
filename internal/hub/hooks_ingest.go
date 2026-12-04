package hub

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	"image/jpeg"
	"image/png"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/store"
)

// 外部事件接收入口（R-507）：POST /in/{token}
// 不走网页登录或设备 token，独立走请求头密钥鉴权（X-Kitestring-Secret 或 Authorization: Bearer）；
// 支持 application/json 与 multipart/form-data（文件随事件同一请求上传，D-8768）。

// hookRateLimiter 是每个接收地址的每分钟滑动窗口限流器。
type hookRateLimiter struct {
	mu      sync.Mutex
	buckets map[string][]time.Time
}

func newHookRateLimiter() *hookRateLimiter {
	return &hookRateLimiter{buckets: map[string][]time.Time{}}
}

func (l *hookRateLimiter) allow(hookID string, limit int, now time.Time) bool {
	if limit <= 0 {
		limit = store.DefaultHookRateLimitPerMin
	}
	cutoff := now.Add(-time.Minute)
	l.mu.Lock()
	defer l.mu.Unlock()
	prev := l.buckets[hookID]
	kept := prev[:0]
	for _, t := range prev {
		if t.After(cutoff) {
			kept = append(kept, t)
		}
	}
	if len(kept) >= limit {
		l.buckets[hookID] = kept
		return false
	}
	l.buckets[hookID] = append(kept, now)
	return true
}

// ---------- PII 校验（D-7358 / R-507：来源用户字段像邮箱、手机号的拒收） ----------

var (
	piiEmailRe       = regexp.MustCompile(`(?i)[a-z0-9._%+\-]+@[a-z0-9.\-]+\.[a-z]{2,}`)
	piiCNPhoneRe     = regexp.MustCompile(`(^|\D)(\+?86[\s\-]?)?1[3-9]\d[\s\-]?\d{4}[\s\-]?\d{4}(\D|$)`)
	piiIntlPhoneRe   = regexp.MustCompile(`(^|\s)\+[1-9]\d{0,2}[\s\-]?\(?\d{2,4}\)?[\s\-]?\d{3,4}[\s\-]?\d{3,4}(\s|$)`)
	piiUSPhoneRe     = regexp.MustCompile(`(^|\D)\(\d{3}\)[\s\-]?\d{3}[\s\-]?\d{4}(\D|$)`)
	piiDashPhoneRe   = regexp.MustCompile(`^\d{3,4}[\s\-]\d{3,4}[\s\-]\d{3,4}$`)
	piiPureDigitsRe  = regexp.MustCompile(`^\d{10,15}$`)
)

// looksLikeEmailOrPhone 检测来源用户字段是否像邮箱或手机号。
// 允许匿名 ID（如 anon-3f9c2a、gh-anon-5521、u_91be07、UUID）。
func looksLikeEmailOrPhone(s string) bool {
	s = strings.TrimSpace(s)
	if s == "" {
		return false
	}
	if piiEmailRe.MatchString(s) {
		return true
	}
	if piiCNPhoneRe.MatchString(s) || piiIntlPhoneRe.MatchString(s) || piiUSPhoneRe.MatchString(s) || piiDashPhoneRe.MatchString(s) || piiPureDigitsRe.MatchString(s) {
		return true
	}
	return false
}

// ---------- 鉴权 ----------

func extractHookSecret(r *http.Request) string {
	if v := strings.TrimSpace(r.Header.Get("X-Kitestring-Secret")); v != "" {
		return v
	}
	auth := strings.TrimSpace(r.Header.Get("Authorization"))
	if len(auth) > 7 && strings.EqualFold(auth[:7], "Bearer ") {
		return strings.TrimSpace(auth[7:])
	}
	return ""
}

func verifyHookSecret(hk store.Hook, raw string, now time.Time) bool {
	if raw == "" || hk.SecretHash == "" {
		return false
	}
	got := sha256Hex(raw)
	if subtle.ConstantTimeCompare([]byte(got), []byte(hk.SecretHash)) == 1 {
		return true
	}
	if hk.PrevSecretHash != "" && hk.PrevSecretUntil != nil && now.Before(*hk.PrevSecretUntil) {
		if subtle.ConstantTimeCompare([]byte(got), []byte(hk.PrevSecretHash)) == 1 {
			return true
		}
	}
	return false
}

// ---------- 请求体解析 ----------

type hookIngestPayload struct {
	Type          string         `json:"type"`
	Level         string         `json:"level"`
	Title         string         `json:"title"`
	Body          string         `json:"body"`
	DedupKey      string         `json:"dedup_key"`
	CorrelationID string         `json:"correlation_id"`
	OccurredAt    string         `json:"occurred_at"`
	SourceUser    string         `json:"source_user"`
	Extra         map[string]any `json:"extra"`
}

func stringifyExtra(in map[string]any) (map[string]string, error) {
	if len(in) == 0 {
		return map[string]string{}, nil
	}
	if len(in) > 64 {
		return nil, errors.New("附加信息字段不能超过 64 个")
	}
	out := make(map[string]string, len(in))
	total := 0
	for k, v := range in {
		k = strings.TrimSpace(k)
		if k == "" {
			continue
		}
		var sv string
		switch x := v.(type) {
		case nil:
			sv = ""
		case string:
			sv = x
		case bool:
			sv = strconv.FormatBool(x)
		case float64:
			sv = strconv.FormatFloat(x, 'f', -1, 64)
		default:
			b, _ := json.Marshal(x)
			sv = string(b)
		}
		total += len(k) + len(sv)
		if total > 16*1024 {
			return nil, errors.New("附加信息总大小不能超过 16 KB")
		}
		out[k] = sv
	}
	return out, nil
}

func writeHookErr(w http.ResponseWriter, status int, code, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"error": map[string]string{
			"code":    code,
			"message": msg,
		},
	})
}

// ---------- 附件类型校验与图片隐私清理重编码 ----------

func hookFileAllowed(allowed []string, name, detectedMime string) bool {
	if len(allowed) == 0 {
		return false
	}
	baseMime := detectedMime
	if m, _, err := mime.ParseMediaType(detectedMime); err == nil {
		baseMime = strings.ToLower(m)
	} else {
		baseMime = strings.ToLower(strings.TrimSpace(detectedMime))
	}
	ext := strings.ToLower(filepath.Ext(name))
	for _, pat := range allowed {
		pat = strings.ToLower(strings.TrimSpace(pat))
		if pat == "" {
			continue
		}
		if pat == "*" || pat == "*/*" {
			return true
		}
		if strings.HasPrefix(pat, ".") {
			if ext != "" && ext == pat {
				return true
			}
			continue
		}
		if strings.HasSuffix(pat, "/*") {
			prefix := strings.TrimSuffix(pat, "*")
			if strings.HasPrefix(baseMime, prefix) {
				return true
			}
			continue
		}
		if baseMime == pat {
			return true
		}
	}
	return false
}

// sanitizeHookImage 把 PNG / JPEG 重新编码，彻底去除 EXIF / GPS / 相机注释等隐私元数据（D-8768）。
// 无法解码的返回原数据与错误（调用方拒绝伪造图片）。
func sanitizeHookImage(data []byte, detectedMime string) ([]byte, string, error) {
	baseMime := detectedMime
	if m, _, err := mime.ParseMediaType(detectedMime); err == nil {
		baseMime = strings.ToLower(m)
	}
	if baseMime != "image/jpeg" && baseMime != "image/png" {
		return data, detectedMime, nil
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width < 1 || cfg.Height < 1 || cfg.Width*cfg.Height > 100<<20 {
		return nil, "", errors.New("图片内容损坏或尺寸超限")
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, "", errors.New("图片解码失败")
	}
	var out bytes.Buffer
	switch format {
	case "jpeg":
		if err := jpeg.Encode(&out, img, &jpeg.Options{Quality: 88}); err != nil {
			return nil, "", err
		}
		return out.Bytes(), "image/jpeg", nil
	case "png":
		if err := png.Encode(&out, img); err != nil {
			return nil, "", err
		}
		return out.Bytes(), "image/png", nil
	default:
		return data, detectedMime, nil
	}
}

func (h *Hub) storeHookAttachment(ctx context.Context, hk store.Hook, fh *multipart.FileHeader, expiresAt time.Time) (store.HookEventFile, int64, string, int, error) {
	maxFile := hk.AttachmentPolicy.EffectiveMaxFileBytes()
	if fh.Size > maxFile {
		return store.HookEventFile{}, 0, "file_too_large", http.StatusRequestEntityTooLarge,
			fmt.Errorf("附件「%s」超过单个文件大小上限（%d MB）", fh.Filename, max(1, maxFile>>20))
	}
	f, err := fh.Open()
	if err != nil {
		return store.HookEventFile{}, 0, "invalid_payload", http.StatusBadRequest, errors.New("读取附件失败")
	}
	defer f.Close()

	raw, err := io.ReadAll(io.LimitReader(f, maxFile+1))
	if err != nil {
		return store.HookEventFile{}, 0, "invalid_payload", http.StatusBadRequest, errors.New("读取附件失败")
	}
	if int64(len(raw)) > maxFile {
		return store.HookEventFile{}, 0, "file_too_large", http.StatusRequestEntityTooLarge,
			fmt.Errorf("附件「%s」超过单个文件大小上限（%d MB）", fh.Filename, max(1, maxFile>>20))
	}
	head := raw
	if len(head) > 512 {
		head = head[:512]
	}
	name := filepath.Base(fh.Filename)
	if name == "." || name == "/" || name == "" {
		name = "attachment"
	}
	typ := fileMime(name, head)
	if !hookFileAllowed(hk.AttachmentPolicy.EffectiveAllowedTypes(), name, typ) {
		return store.HookEventFile{}, 0, "file_type_not_allowed", http.StatusBadRequest,
			fmt.Errorf("附件类型未声明（%s / %s）", name, typ)
	}

	// 图片重编码并去掉 EXIF / GPS 隐私元数据（D-8768）
	isImg := protocol.IsImage(typ)
	if isImg {
		clean, cleanMime, err := sanitizeHookImage(raw, typ)
		if err != nil {
			return store.HookEventFile{}, 0, "invalid_payload", http.StatusBadRequest, err
		}
		raw, typ = clean, cleanMime
	}

	if err := h.checkFiles(); err != nil {
		return store.HookEventFile{}, 0, "storage_unavailable", http.StatusServiceUnavailable, errors.New("附件存储不可用：" + err.Error())
	}

	sum := sha256.Sum256(raw)
	ref, err := h.store.CreateFile(ctx, name, typ, hex.EncodeToString(sum[:]), int64(len(raw)), "hook:"+hk.ID)
	if err != nil {
		return store.HookEventFile{}, 0, "internal_error", http.StatusInternalServerError, err
	}
	if h.filesDir != "" {
		if err := os.MkdirAll(h.filesDir, 0o700); err != nil {
			_ = h.store.DeleteFile(ctx, ref.ID)
			return store.HookEventFile{}, 0, "internal_error", http.StatusInternalServerError, err
		}
		if err := os.WriteFile(h.filePath(ref.ID), raw, 0o600); err != nil {
			_ = h.store.DeleteFile(ctx, ref.ID)
			return store.HookEventFile{}, 0, "internal_error", http.StatusInternalServerError, err
		}
		// 为图片预生成缩略图（D-8768），后续可直接走 /api/files/{id}?w=480 与加速地址
		if isImg {
			h.thumbFile(ref.ID, typ, 480)
		}
	}

	expCopy := expiresAt
	return store.HookEventFile{
		ID:        ref.ID,
		Name:      ref.Name,
		Mime:      ref.Mime,
		Size:      ref.Size,
		IsImage:   isImg,
		ExpiresAt: &expCopy,
	}, ref.Size, "", 0, nil
}

// ---------- 主接收处理器：POST /in/{token} ----------

func (h *Hub) handleHookIngest(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	now := time.Now().UTC()
	token := strings.TrimSpace(r.PathValue("token"))
	if token == "" {
		writeHookErr(w, http.StatusNotFound, "hook_not_found", "接收地址不存在")
		return
	}

	hk, err := h.store.GetHookByToken(ctx, token)
	if errors.Is(err, store.ErrNotFound) {
		writeHookErr(w, http.StatusNotFound, "hook_not_found", "接收地址不存在")
		return
	}
	if err != nil {
		writeHookErr(w, http.StatusInternalServerError, "internal_error", err.Error())
		return
	}

	reject := func(status int, code, reason string) {
		_ = h.store.RecordHookRejection(ctx, hk.ID, code, reason, now)
		h.broker.publish("hooks")
		writeHookErr(w, status, code, reason)
	}

	// 1. 地址状态检查（未批准、已撤销、暂停接收一律拒收并计数）
	switch hk.State {
	case store.HookStatePending:
		reject(http.StatusForbidden, "hook_pending", "接收地址尚未批准")
		return
	case store.HookStateRevoked:
		reject(http.StatusForbidden, "hook_revoked", "地址已撤销")
		return
	case store.HookStateOff:
		reject(http.StatusServiceUnavailable, "hook_paused", "接收已暂停")
		return
	case store.HookStateOn:
	default:
		reject(http.StatusForbidden, "hook_disabled", "接收地址不可用")
		return
	}

	// 2. 请求头密钥鉴权（含换密钥后 24 小时旧密钥宽限）
	rawSecret := extractHookSecret(r)
	if !verifyHookSecret(hk, rawSecret, now) {
		reject(http.StatusUnauthorized, "invalid_secret", "密钥错误")
		return
	}

	// 3. 频率限制
	if !h.hookLimiter.allow(hk.ID, hk.RateLimitPerMin, now) {
		w.Header().Set("Retry-After", "60")
		reject(http.StatusTooManyRequests, "rate_limited", "超过频率限额")
		return
	}

	// 4. 读取请求体（JSON 或 multipart/form-data）
	maxReqBytes := int64(hk.BodyMaxBytes) + 64*1024
	if hk.AttachmentPolicy.Enabled {
		maxReqBytes += hk.AttachmentPolicy.EffectiveMaxTotalBytes() + (1 << 20)
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxReqBytes)

	var payload hookIngestPayload
	var uploadedHeaders []*multipart.FileHeader

	ct := r.Header.Get("Content-Type")
	mediaType, _, _ := mime.ParseMediaType(ct)
	if mediaType == "multipart/form-data" {
		if err := r.ParseMultipartForm(min(maxReqBytes, 32<<20)); err != nil {
			var tooBig *http.MaxBytesError
			if errors.As(err, &tooBig) {
				reject(http.StatusRequestEntityTooLarge, "body_too_large", "请求体超过大小上限")
				return
			}
			reject(http.StatusBadRequest, "invalid_payload", "无法解析 multipart 请求")
			return
		}
		if r.MultipartForm != nil {
			defer r.MultipartForm.RemoveAll()
		}
		if rawJSON := strings.TrimSpace(r.FormValue("payload")); rawJSON != "" {
			if err := json.Unmarshal([]byte(rawJSON), &payload); err != nil {
				reject(http.StatusBadRequest, "invalid_payload", "payload 字段 JSON 格式不正确")
				return
			}
		} else {
			payload.Type = r.FormValue("type")
			payload.Level = r.FormValue("level")
			payload.Title = r.FormValue("title")
			payload.Body = r.FormValue("body")
			payload.DedupKey = r.FormValue("dedup_key")
			payload.CorrelationID = r.FormValue("correlation_id")
			payload.OccurredAt = r.FormValue("occurred_at")
			payload.SourceUser = r.FormValue("source_user")
			if extraRaw := strings.TrimSpace(r.FormValue("extra")); extraRaw != "" {
				var ex map[string]any
				if err := json.Unmarshal([]byte(extraRaw), &ex); err != nil {
					reject(http.StatusBadRequest, "invalid_payload", "extra 字段 JSON 格式不正确")
					return
				}
				payload.Extra = ex
			}
		}
		if r.MultipartForm != nil {
			for _, fieldName := range []string{"file", "files"} {
				uploadedHeaders = append(uploadedHeaders, r.MultipartForm.File[fieldName]...)
			}
		}
	} else {
		rawBody, err := io.ReadAll(r.Body)
		if err != nil {
			var tooBig *http.MaxBytesError
			if errors.As(err, &tooBig) {
				reject(http.StatusRequestEntityTooLarge, "body_too_large", "请求体超过大小上限")
				return
			}
			reject(http.StatusBadRequest, "invalid_payload", "读取请求体失败")
			return
		}
		if err := json.Unmarshal(rawBody, &payload); err != nil {
			reject(http.StatusBadRequest, "invalid_payload", "JSON 格式不正确")
			return
		}
	}

	// 5. 校验必填字段、声明类型、声明级别、正文大小、来源用户 PII
	evType := strings.TrimSpace(payload.Type)
	if evType == "" {
		reject(http.StatusBadRequest, "invalid_payload", "缺少事件类型（type）")
		return
	}
	declType, ok := hk.FindType(evType)
	if !ok {
		reject(http.StatusBadRequest, "undeclared_type", fmt.Sprintf("类型未声明（%s）", evType))
		return
	}
	levels := declType.EffectiveLevels()
	evLevel := strings.TrimSpace(payload.Level)
	if evLevel == "" {
		// 省略级别时取该类型声明的最低一档
		evLevel = levels[len(levels)-1]
	}
	levelIdx := slices.Index(levels, evLevel)
	if levelIdx < 0 {
		reject(http.StatusBadRequest, "undeclared_level", fmt.Sprintf("级别未声明（%s）", evLevel))
		return
	}
	title := strings.TrimSpace(payload.Title)
	if title == "" {
		reject(http.StatusBadRequest, "invalid_payload", "缺少事件标题（title）")
		return
	}
	if len(title) > 500 {
		reject(http.StatusRequestEntityTooLarge, "body_too_large", "事件标题超过 500 字节上限")
		return
	}
	bodyMax := hk.BodyMaxBytes
	if bodyMax <= 0 {
		bodyMax = store.DefaultHookBodyMaxBytes
	}
	if len(payload.Body) > bodyMax {
		reject(http.StatusRequestEntityTooLarge, "body_too_large", fmt.Sprintf("正文超过大小上限（%d 字节）", bodyMax))
		return
	}
	sourceUser := strings.TrimSpace(payload.SourceUser)
	if looksLikeEmailOrPhone(sourceUser) {
		reject(http.StatusBadRequest, "pii_rejected", "来源用户像邮箱或手机号")
		return
	}
	extra, err := stringifyExtra(payload.Extra)
	if err != nil {
		reject(http.StatusRequestEntityTooLarge, "body_too_large", err.Error())
		return
	}
	occurredAt := now
	if s := strings.TrimSpace(payload.OccurredAt); s != "" {
		if t, err := time.Parse(time.RFC3339, s); err == nil {
			occurredAt = t.UTC()
		} else {
			reject(http.StatusBadRequest, "invalid_payload", "occurred_at 时间格式需为 RFC3339")
			return
		}
	}

	// 6. 校验并存储随请求上传的附件（D-8768）
	var savedFiles []store.HookEventFile
	var filesExpiresAt *time.Time
	if len(uploadedHeaders) > 0 {
		if !hk.AttachmentPolicy.Enabled {
			reject(http.StatusBadRequest, "attachments_disabled", "该接收地址未开启附件上传")
			return
		}
		maxFiles := hk.AttachmentPolicy.EffectiveMaxFiles()
		if len(uploadedHeaders) > maxFiles {
			reject(http.StatusBadRequest, "too_many_files", fmt.Sprintf("单条事件附件数量超过上限（最多 %d 个）", maxFiles))
			return
		}
		maxTotal := hk.AttachmentPolicy.EffectiveMaxTotalBytes()
		var totalSize int64
		fExp := now.Add(time.Duration(hk.EffectiveFileRetention()) * 24 * time.Hour)
		cleanupUploaded := func() {
			for _, sf := range savedFiles {
				_ = h.store.DeleteFile(ctx, sf.ID)
				if h.filesDir != "" {
					_ = os.Remove(h.filePath(sf.ID))
				}
			}
		}
		for _, fh := range uploadedHeaders {
			sf, sz, errCode, httpStatus, err := h.storeHookAttachment(ctx, hk, fh, fExp)
			if err != nil {
				cleanupUploaded()
				reject(httpStatus, errCode, err.Error())
				return
			}
			totalSize += sz
			if totalSize > maxTotal {
				cleanupUploaded()
				_ = h.store.DeleteFile(ctx, sf.ID)
				if h.filesDir != "" {
					_ = os.Remove(h.filePath(sf.ID))
				}
				reject(http.StatusRequestEntityTooLarge, "file_too_large", fmt.Sprintf("附件总大小超过上限（%d MB）", max(1, maxTotal>>20)))
				return
			}
			savedFiles = append(savedFiles, sf)
		}
		filesExpiresAt = &fExp
	}

	// 7. 入库或同去重键合并计次
	dedupKey := strings.TrimSpace(payload.DedupKey)
	corrID := strings.TrimSpace(payload.CorrelationID)
	evExpiresAt := now.Add(time.Duration(hk.EffectiveEventRetention(evType)) * 24 * time.Hour)

	rules, err := h.store.ListHookRules(ctx, hk.ID)
	if err != nil {
		writeHookErr(w, http.StatusInternalServerError, "internal_error", err.Error())
		return
	}

	var ev store.HookEvent
	deduped := false
	if dedupKey != "" {
		if existing, err := h.store.FindHookEventByDedup(ctx, hk.ID, dedupKey, now); err == nil {
			deduped = true
			existing.Count++
			existing.LastSeenAt = now
			existing.ExpiresAt = evExpiresAt
			if corrID != "" {
				existing.CorrelationID = corrID
			}
			if len(savedFiles) > 0 {
				existing.Files = append(existing.Files, savedFiles...)
				existing.FilesExpiresAt = filesExpiresAt
			}
			existing.Logs = append(existing.Logs, store.HookEventLog{
				At:   now,
				Text: fmt.Sprintf("同一去重键第 %d 次，已合并计次", existing.Count),
			})
			ev, err = h.store.SaveHookEvent(ctx, existing)
			if err != nil {
				writeHookErr(w, http.StatusInternalServerError, "internal_error", err.Error())
				return
			}
		}
	}

	if !deduped {
		ev, err = h.store.CreateHookEvent(ctx, store.HookEvent{
			HookID:         hk.ID,
			ProjectID:      hk.ProjectID,
			EventType:      evType,
			Level:          evLevel,
			LevelIndex:     levelIdx,
			LevelCount:     len(levels),
			Title:          title,
			Body:           payload.Body,
			DedupKey:       dedupKey,
			CorrelationID:  corrID,
			SourceUser:     sourceUser,
			Extra:          extra,
			OccurredAt:     occurredAt,
			FirstSeenAt:    now,
			LastSeenAt:     now,
			Count:          1,
			Status:         store.HookEvNew,
			Logs:           []store.HookEventLog{{At: now, Text: "纸鸢收到事件"}},
			Files:          savedFiles,
			ExpiresAt:      evExpiresAt,
			FilesExpiresAt: filesExpiresAt,
		})
		if err != nil {
			writeHookErr(w, http.StatusInternalServerError, "internal_error", err.Error())
			return
		}
	}

	// 8. 按有序规则执行分流（命中第一条即执行；同去重键 10 分钟内只唤醒一次）
	ev, actions := h.executeHookRule(ctx, hk, rules, ev, now)
	h.broker.publish("hooks")

	w.Header().Set("Content-Type", "application/json")
	if deduped {
		w.WriteHeader(http.StatusOK)
	} else {
		w.WriteHeader(http.StatusCreated)
	}
	_ = json.NewEncoder(w).Encode(map[string]any{
		"code":    ev.Code,
		"id":      ev.ID,
		"deduped": deduped,
		"count":   ev.Count,
		"status":  ev.Status,
		"actions": actions,
	})
}
