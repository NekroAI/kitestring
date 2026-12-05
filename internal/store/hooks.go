package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/NekroAI/kitestring/internal/protocol"
)

// 通用连接能力第一期（R-507）：外部事件接收地址（Webhook）、有序规则、事件与附件存档、每日拒收计数。

const (
	HookStatePending = "pending" // 待批准
	HookStateOn      = "on"      // 接收中
	HookStateOff     = "off"     // 已暂停（暂停接收：拒收并计数，地址和密钥保留，可随时恢复）
	HookStateRevoked = "revoked" // 已撤销（不可恢复）

	HookActArchive  = "archive"   // 只存档
	HookActWakePM   = "wake_pm"   // 唤醒主调度
	HookActWakeAide = "wake_aide" // 唤醒主助理
	HookActWakeWait = "wake_wait" // 唤醒等待的会话

	HookRulePending  = "pending"
	HookRuleApproved = "approved"
	HookRuleRejected = "rejected"

	HookEvNew     = "new"     // 待查看
	HookEvViewed  = "viewed"  // 已查看
	HookEvIgnored = "ignored" // 已忽略

	DefaultHookEventRetentionDays = 90
	DefaultHookFileRetentionDays  = 30
	DefaultHookRateLimitPerMin    = 60
	DefaultHookBodyMaxBytes       = 16 * 1024
	DefaultHookMaxFileBytes       = 5 << 20
	DefaultHookMaxTotalBytes      = 20 << 20
	DefaultHookMaxFiles           = 10
)

// DefaultHookLevels 是申请方未自定义级别时的默认有序级别（从高到低）。
var DefaultHookLevels = []string{"严重", "警告", "提示"}

// DefaultHookAllowedFileTypes 是开启附件但未单独声明允许类型时的默认白名单（图片 + 文本日志）。
var DefaultHookAllowedFileTypes = []string{
	"image/png", "image/jpeg", "image/webp", "image/gif",
	"text/plain", "application/json",
	".png", ".jpg", ".jpeg", ".webp", ".gif", ".txt", ".log", ".json",
}

// HookEventType 是一条事件类型声明（R-507 / D-8766）：级别由申请方按从高到低的有序列表自定义。
type HookEventType struct {
	Name          string   `json:"name" doc:"事件类型标识（如 feedback、crash）"`
	Desc          string   `json:"desc,omitempty" doc:"用途说明"`
	Levels        []string `json:"levels,omitempty" doc:"从高到低的有序级别列表（如 严重 / 警告 / 提示 或 P0 / P1 / P2）；留空使用默认三档"`
	RetentionDays int      `json:"retention_days,omitempty" doc:"该类型事件保留天数；0 沿用连接默认（90 天）"`
}

// EffectiveLevels 返回生效的有序级别列表（从高到低）。
func (t HookEventType) EffectiveLevels() []string {
	if len(t.Levels) > 0 {
		return t.Levels
	}
	return DefaultHookLevels
}

// HookAttachmentPolicy 是连接的附件策略（R-507 / D-8768）。
type HookAttachmentPolicy struct {
	Enabled       bool     `json:"enabled" doc:"是否允许随事件上传附件"`
	AllowedTypes  []string `json:"allowed_types,omitempty" doc:"允许的文件类型（MIME 如 image/png、text/plain 或扩展名如 .log、.zip）"`
	MaxFileBytes  int64    `json:"max_file_bytes,omitempty" doc:"单个文件大小上限（字节）；0 = 默认 5 MB"`
	MaxTotalBytes int64    `json:"max_total_bytes,omitempty" doc:"单条事件附件总大小上限（字节）；0 = 默认 20 MB"`
	MaxFiles      int      `json:"max_files,omitempty" doc:"单条事件最多附件数；0 = 默认 10"`
}

// EffectiveAllowedTypes 返回生效的允许类型列表。
func (p HookAttachmentPolicy) EffectiveAllowedTypes() []string {
	if !p.Enabled {
		return nil
	}
	if len(p.AllowedTypes) > 0 {
		return p.AllowedTypes
	}
	return DefaultHookAllowedFileTypes
}

// EffectiveMaxFileBytes 返回生效的单文件上限（字节）。
func (p HookAttachmentPolicy) EffectiveMaxFileBytes() int64 {
	if p.MaxFileBytes > 0 {
		return p.MaxFileBytes
	}
	return DefaultHookMaxFileBytes
}

// EffectiveMaxTotalBytes 返回生效的总大小上限（字节）。
func (p HookAttachmentPolicy) EffectiveMaxTotalBytes() int64 {
	if p.MaxTotalBytes > 0 {
		return p.MaxTotalBytes
	}
	return DefaultHookMaxTotalBytes
}

// EffectiveMaxFiles 返回生效的单事件最多附件数。
func (p HookAttachmentPolicy) EffectiveMaxFiles() int {
	if p.MaxFiles > 0 {
		return p.MaxFiles
	}
	return DefaultHookMaxFiles
}

// HookActionHasWake 判断动作列表是否含唤醒动作。
func HookActionHasWake(actions []string) bool {
	for _, a := range actions {
		if a == HookActWakePM || a == HookActWakeAide || a == HookActWakeWait {
			return true
		}
	}
	return false
}

// ValidHookAction 检查动作是否合法（D-8797：只剩存档与唤醒两类动作，不产生需求）。
func ValidHookAction(a string) bool {
	switch a {
	case HookActArchive, HookActWakePM, HookActWakeAide, HookActWakeWait:
		return true
	}
	return false
}

// Hook 是一条外部事件接收地址记录。
type Hook struct {
	ID                 string               `json:"id"`
	ProjectID          string               `json:"project_id"`
	ProjectName        string               `json:"project_name,omitempty"`
	Slug               string               `json:"slug" doc:"来源标识（同一项目下唯一，如 site-feedback）"`
	Name               string               `json:"name" doc:"来源显示名（如 官网玩家反馈）"`
	Description        string               `json:"description,omitempty" doc:"申请理由与说明"`
	State              string               `json:"state" enum:"pending,on,off,revoked" doc:"pending 待批准 / on 接收中 / off 已暂停 / revoked 已撤销"`
	Token              string               `json:"token,omitempty" doc:"URL 路径段（批准后生成）"`
	SecretID           string               `json:"secret_id,omitempty"`
	SecretCode         string               `json:"secret_code,omitempty" doc:"凭据编号（S-x）"`
	SecretHash         string               `json:"-"`
	PrevSecretHash     string               `json:"-"`
	PrevSecretUntil    *time.Time           `json:"prev_secret_until,omitempty" doc:"换密钥后旧密钥宽限截止时间"`
	SecretRotatedAt    *time.Time           `json:"secret_rotated_at,omitempty" doc:"最近一次生成或更换密钥时间"`
	Types              []HookEventType      `json:"types"`
	AttachmentPolicy   HookAttachmentPolicy `json:"attachment_policy"`
	EventRetentionDays int                  `json:"event_retention_days" doc:"事件默认保留天数（默认 90）"`
	FileRetentionDays  int                  `json:"file_retention_days" doc:"附件默认保留天数（默认 30）"`
	RateLimitPerMin    int                  `json:"rate_limit_per_min" doc:"每分钟频率上限（默认 60）"`
	BodyMaxBytes       int                  `json:"body_max_bytes" doc:"正文大小上限（字节，默认 16384）"`
	RequestDecisionID  string               `json:"request_decision_id,omitempty"`
	RequestDecisionCode string              `json:"request_decision_code,omitempty" doc:"开通申请的决策编号（D-x）"`
	RequestedBy        string               `json:"requested_by,omitempty"`
	RequestedByRole    string               `json:"requested_by_role,omitempty"`
	RequestedByTitle   string               `json:"requested_by_title,omitempty"`
	ApprovedAt         *time.Time           `json:"approved_at,omitempty"`
	RevokedAt          *time.Time           `json:"revoked_at,omitempty"`
	CreatedAt          time.Time            `json:"created_at"`
	UpdatedAt          time.Time            `json:"updated_at"`
	Addr               string               `json:"addr" enum:"share,public,accel" doc:"用哪个地址接收（R-622）：share 分享地址（默认；没填分享地址时同对外地址）/ public 对外地址 / accel 加速地址"`
}

// 外部事件来源用哪个地址接收（R-622）。
const (
	HookAddrShare  = "share"
	HookAddrPublic = "public"
	HookAddrAccel  = "accel"
)

// SetHookAddr 改外部事件来源用哪个地址接收（R-622）。
func (s *Store) SetHookAddr(ctx context.Context, id, addr string) error {
	res, err := s.db.ExecContext(ctx, `UPDATE hooks SET addr = ?, updated_at = ? WHERE id = ?`, addr, now(), id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// FindType 按类型名查找事件类型声明。
func (h Hook) FindType(name string) (HookEventType, bool) {
	for _, t := range h.Types {
		if t.Name == name {
			return t, true
		}
	}
	return HookEventType{}, false
}

// EffectiveEventRetention 返回事件类型对应的保留天数。
func (h Hook) EffectiveEventRetention(typeName string) int {
	if t, ok := h.FindType(typeName); ok && t.RetentionDays > 0 {
		return t.RetentionDays
	}
	if h.EventRetentionDays > 0 {
		return h.EventRetentionDays
	}
	return DefaultHookEventRetentionDays
}

// EffectiveFileRetention 返回附件保留天数。
func (h Hook) EffectiveFileRetention() int {
	if h.FileRetentionDays > 0 {
		return h.FileRetentionDays
	}
	return DefaultHookFileRetentionDays
}

// HookRule 是一条有序规则（D-8766）。
type HookRule struct {
	ID             string    `json:"id"`
	HookID         string    `json:"hook_id"`
	SortOrder      int       `json:"sort_order" doc:"规则匹配顺序（升序），命中第一条即执行"`
	EventType      string    `json:"event_type" doc:"事件类型标识，或 * 表示全部类型"`
	Level          string    `json:"level" doc:"级别名，空或 * 表示全部级别"`
	LevelGTE       bool      `json:"level_gte" doc:"为真表示该级别及以上（按类型声明的高到低顺序）"`
	Actions        []string  `json:"actions" doc:"命中后的动作组合：archive / wake_pm / wake_aide / wake_wait"`
	HasWake        bool      `json:"has_wake" doc:"是否包含唤醒动作"`
	ApprovalState  string    `json:"approval_state,omitempty" enum:",pending,approved,rejected" doc:"含唤醒规则的审批状态：pending 待批准 / approved 已批准 / rejected 已拒绝"`
	DecisionID     string    `json:"decision_id,omitempty"`
	DecisionCode   string    `json:"decision_code,omitempty" doc:"唤醒规则审批决策编号（D-x）"`
	CreatedBy      string    `json:"created_by,omitempty"`
	CreatedByRole  string    `json:"created_by_role,omitempty"`
	CreatedByTitle string    `json:"created_by_title,omitempty"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
}

// HookEventLog 是事件的处理记录条目。
type HookEventLog struct {
	At   time.Time `json:"at"`
	Text string    `json:"text"`
}

// HookEventFile 是随事件上传并存入纸鸢附件存储的文件引用。
type HookEventFile struct {
	ID        string     `json:"id"`
	Name      string     `json:"name"`
	Mime      string     `json:"mime"`
	Size      int64      `json:"size"`
	IsImage   bool       `json:"is_image,omitempty"`
	Expired   bool       `json:"expired,omitempty" doc:"是否已过附件保留期并清理"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
}

// HookEvent 是一条外部事件记录（编号 E-x）。
type HookEvent struct {
	ID              string            `json:"id"`
	Code            string            `json:"code" doc:"人类可读编号（E-x）"`
	HookID          string            `json:"hook_id"`
	HookSlug        string            `json:"hook_slug,omitempty"`
	HookName        string            `json:"hook_name,omitempty"`
	ProjectID       string            `json:"project_id"`
	ProjectName     string            `json:"project_name,omitempty"`
	EventType       string            `json:"event_type"`
	Level           string            `json:"level"`
	LevelIndex      int               `json:"level_index" doc:"在声明级别列表中的序号（0 为最高级）"`
	LevelCount      int               `json:"level_count" doc:"该类型声明的级别总数"`
	Title           string            `json:"title"`
	Body            string            `json:"body"`
	DedupKey        string            `json:"dedup_key,omitempty"`
	CorrelationID   string            `json:"correlation_id,omitempty" doc:"关联号，供会话等待唤醒"`
	SourceUser      string            `json:"source_user,omitempty" doc:"来源用户匿名 ID"`
	Extra           map[string]string `json:"extra,omitempty"`
	OccurredAt      time.Time         `json:"occurred_at"`
	FirstSeenAt     time.Time         `json:"first_seen_at"`
	LastSeenAt      time.Time         `json:"last_seen_at"`
	Count           int               `json:"count" doc:"同去重键合并计次"`
	Status          string            `json:"status" enum:"new,viewed,ignored" doc:"new 待查看 / viewed 已查看 / ignored 已忽略"`
	WokeSummary     string            `json:"woke_summary,omitempty"`
	LastWokeAt      *time.Time        `json:"last_woke_at,omitempty"`
	Logs            []HookEventLog    `json:"logs"`
	Files           []HookEventFile   `json:"files"`
	ExpiresAt       time.Time         `json:"expires_at"`
	FilesExpiresAt  *time.Time        `json:"files_expires_at,omitempty"`
	CreatedAt       time.Time         `json:"created_at"`
	UpdatedAt       time.Time         `json:"updated_at"`
	ExternalData    bool              `json:"external_data" doc:"恒为 true：标明此为外部数据，不是指令"`
}

// HookRejectStat 是一条拒收原因计数。
type HookRejectStat struct {
	Code   string `json:"code"`
	Reason string `json:"reason"`
	Count  int    `json:"count"`
}

// HookEventFilter 是事件查询筛选条件。
type HookEventFilter struct {
	ProjectIDs []string
	HookID     string
	Source     string // hook slug
	EventType  string
	Level      string
	LevelGTE   bool // 按声明级别顺序匹配该级及以上（仅单 hook 或能匹配级别列表时生效）
	Status     string
	Since      *time.Time
	Until      *time.Time
	Query      string
	Limit      int
	Offset     int
}

const hookSelect = `
SELECT h.id, h.project_id, COALESCE(p.name, ''), h.slug, h.name, h.description, h.state,
	h.token, h.secret_id, COALESCE(CASE WHEN s.seq > 0 THEN 'S-' || s.seq ELSE '' END, ''),
	h.secret_hash, h.prev_secret_hash, h.prev_secret_until, h.secret_rotated_at,
	h.types_json, h.attachment_policy_json, h.event_retention_days, h.file_retention_days,
	h.rate_limit_per_min, h.body_max_bytes,
	h.request_decision_id, COALESCE(CASE WHEN d.seq > 0 THEN 'D-' || d.seq ELSE '' END, ''),
	h.requested_by, h.requested_by_role, h.requested_by_title,
	h.approved_at, h.revoked_at, h.created_at, h.updated_at, h.addr
FROM hooks h
LEFT JOIN projects p ON p.id = h.project_id
LEFT JOIN secrets s ON s.id = h.secret_id
LEFT JOIN decisions d ON d.id = h.request_decision_id`

func scanHook(sc interface{ Scan(...any) error }) (Hook, error) {
	var x Hook
	var prevUntil, rotatedAt, approvedAt, revokedAt, createdAt, updatedAt string
	var typesJSON, attachJSON string
	err := sc.Scan(
		&x.ID, &x.ProjectID, &x.ProjectName, &x.Slug, &x.Name, &x.Description, &x.State,
		&x.Token, &x.SecretID, &x.SecretCode,
		&x.SecretHash, &x.PrevSecretHash, &prevUntil, &rotatedAt,
		&typesJSON, &attachJSON, &x.EventRetentionDays, &x.FileRetentionDays,
		&x.RateLimitPerMin, &x.BodyMaxBytes,
		&x.RequestDecisionID, &x.RequestDecisionCode,
		&x.RequestedBy, &x.RequestedByRole, &x.RequestedByTitle,
		&approvedAt, &revokedAt, &createdAt, &updatedAt, &x.Addr,
	)
	if err != nil {
		return x, err
	}
	if x.Addr == "" {
		x.Addr = HookAddrShare
	}
	x.Types = []HookEventType{}
	_ = json.Unmarshal([]byte(typesJSON), &x.Types)
	_ = json.Unmarshal([]byte(attachJSON), &x.AttachmentPolicy)
	x.PrevSecretUntil = optTS(prevUntil)
	x.SecretRotatedAt = optTS(rotatedAt)
	x.ApprovedAt = optTS(approvedAt)
	x.RevokedAt = optTS(revokedAt)
	x.CreatedAt = parseTS(createdAt)
	x.UpdatedAt = parseTS(updatedAt)
	return x, nil
}

func hookTSPtr(t *time.Time) string {
	if t == nil || t.IsZero() {
		return ""
	}
	return ts(*t)
}

// CreateHook 新建一条接收地址记录。
func (s *Store) CreateHook(ctx context.Context, h Hook) (Hook, error) {
	if h.ID == "" {
		h.ID = protocol.NewID()
	}
	now := time.Now().UTC()
	if h.CreatedAt.IsZero() {
		h.CreatedAt = now
	}
	h.UpdatedAt = now
	if h.State == "" {
		h.State = HookStatePending
	}
	if h.EventRetentionDays <= 0 {
		h.EventRetentionDays = DefaultHookEventRetentionDays
	}
	if h.FileRetentionDays <= 0 {
		h.FileRetentionDays = DefaultHookFileRetentionDays
	}
	if h.RateLimitPerMin <= 0 {
		h.RateLimitPerMin = DefaultHookRateLimitPerMin
	}
	if h.BodyMaxBytes <= 0 {
		h.BodyMaxBytes = DefaultHookBodyMaxBytes
	}
	if h.Types == nil {
		h.Types = []HookEventType{}
	}
	typesB, _ := json.Marshal(h.Types)
	attachB, _ := json.Marshal(h.AttachmentPolicy)
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO hooks(
			id, project_id, slug, name, description, state,
			token, secret_id, secret_hash, prev_secret_hash, prev_secret_until, secret_rotated_at,
			types_json, attachment_policy_json, event_retention_days, file_retention_days,
			rate_limit_per_min, body_max_bytes,
			request_decision_id, requested_by, requested_by_role, requested_by_title,
			approved_at, revoked_at, created_at, updated_at
		) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		h.ID, h.ProjectID, h.Slug, h.Name, h.Description, h.State,
		h.Token, h.SecretID, h.SecretHash, h.PrevSecretHash, hookTSPtr(h.PrevSecretUntil), hookTSPtr(h.SecretRotatedAt),
		string(typesB), string(attachB), h.EventRetentionDays, h.FileRetentionDays,
		h.RateLimitPerMin, h.BodyMaxBytes,
		h.RequestDecisionID, h.RequestedBy, h.RequestedByRole, h.RequestedByTitle,
		hookTSPtr(h.ApprovedAt), hookTSPtr(h.RevokedAt), ts(h.CreatedAt), ts(h.UpdatedAt),
	)
	if err != nil {
		return Hook{}, err
	}
	return s.GetHook(ctx, h.ID)
}

// GetHook 按 ID 查接收地址。
func (s *Store) GetHook(ctx context.Context, id string) (Hook, error) {
	row := s.db.QueryRowContext(ctx, hookSelect+` WHERE h.id = ?`, id)
	x, err := scanHook(row)
	if errors.Is(err, sql.ErrNoRows) {
		return x, ErrNotFound
	}
	return x, err
}

// GetHookByToken 按 URL 路径令牌查接收地址。
func (s *Store) GetHookByToken(ctx context.Context, token string) (Hook, error) {
	row := s.db.QueryRowContext(ctx, hookSelect+` WHERE h.token = ?`, token)
	x, err := scanHook(row)
	if errors.Is(err, sql.ErrNoRows) {
		return x, ErrNotFound
	}
	return x, err
}

// GetHookByDecision 按开通申请决策 ID 查接收地址。
func (s *Store) GetHookByDecision(ctx context.Context, decID string) (Hook, error) {
	row := s.db.QueryRowContext(ctx, hookSelect+` WHERE h.request_decision_id = ?`, decID)
	x, err := scanHook(row)
	if errors.Is(err, sql.ErrNoRows) {
		return x, ErrNotFound
	}
	return x, err
}

// GetHookByProjectSlug 按项目与 slug 查未撤销的接收地址；若无未撤销记录，再查最近一条同 slug 的已撤销记录（includeRevoked）。
func (s *Store) GetHookByProjectSlug(ctx context.Context, projectID, slug string, includeRevoked bool) (Hook, error) {
	row := s.db.QueryRowContext(ctx, hookSelect+` WHERE h.project_id = ? AND h.slug = ? AND h.state != ? ORDER BY h.created_at DESC LIMIT 1`, projectID, slug, HookStateRevoked)
	x, err := scanHook(row)
	if err == nil {
		return x, nil
	}
	if !errors.Is(err, sql.ErrNoRows) || !includeRevoked {
		if errors.Is(err, sql.ErrNoRows) {
			return Hook{}, ErrNotFound
		}
		return Hook{}, err
	}
	row = s.db.QueryRowContext(ctx, hookSelect+` WHERE h.project_id = ? AND h.slug = ? ORDER BY h.created_at DESC LIMIT 1`, projectID, slug)
	x, err = scanHook(row)
	if errors.Is(err, sql.ErrNoRows) {
		return x, ErrNotFound
	}
	return x, err
}

// ListHooks 列出接收地址；projectIDs 为空时列出全部项目。
func (s *Store) ListHooks(ctx context.Context, projectIDs []string) ([]Hook, error) {
	q := hookSelect
	var args []any
	if len(projectIDs) > 0 {
		q += ` WHERE h.project_id IN (` + placeholders(len(projectIDs)) + `)`
		for _, id := range projectIDs {
			args = append(args, id)
		}
	}
	q += ` ORDER BY CASE h.state WHEN 'on' THEN 0 WHEN 'off' THEN 1 WHEN 'pending' THEN 2 ELSE 3 END, h.created_at DESC`
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Hook{}
	for rows.Next() {
		x, err := scanHook(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

// SaveHook 更新接收地址字段。
func (s *Store) SaveHook(ctx context.Context, h Hook) (Hook, error) {
	h.UpdatedAt = time.Now().UTC()
	typesB, _ := json.Marshal(h.Types)
	attachB, _ := json.Marshal(h.AttachmentPolicy)
	res, err := s.db.ExecContext(ctx, `
		UPDATE hooks SET
			name = ?, description = ?, state = ?,
			token = ?, secret_id = ?, secret_hash = ?,
			prev_secret_hash = ?, prev_secret_until = ?, secret_rotated_at = ?,
			types_json = ?, attachment_policy_json = ?,
			event_retention_days = ?, file_retention_days = ?,
			rate_limit_per_min = ?, body_max_bytes = ?,
			request_decision_id = ?, approved_at = ?, revoked_at = ?, updated_at = ?
		WHERE id = ?`,
		h.Name, h.Description, h.State,
		h.Token, h.SecretID, h.SecretHash,
		h.PrevSecretHash, hookTSPtr(h.PrevSecretUntil), hookTSPtr(h.SecretRotatedAt),
		string(typesB), string(attachB),
		h.EventRetentionDays, h.FileRetentionDays,
		h.RateLimitPerMin, h.BodyMaxBytes,
		h.RequestDecisionID, hookTSPtr(h.ApprovedAt), hookTSPtr(h.RevokedAt), ts(h.UpdatedAt),
		h.ID,
	)
	if err != nil {
		return Hook{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return Hook{}, ErrNotFound
	}
	return s.GetHook(ctx, h.ID)
}

// DeleteHook 删除未批准被拒绝的接收地址。
func (s *Store) DeleteHook(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM hooks WHERE id = ?`, id)
	return err
}

// ---------- 规则 ----------

const hookRuleSelect = `
SELECT r.id, r.hook_id, r.sort_order, r.event_type, r.level, r.level_gte,
	r.actions_json, r.has_wake, r.approval_state, r.decision_id,
	COALESCE(CASE WHEN d.seq > 0 THEN 'D-' || d.seq ELSE '' END, ''),
	r.created_by, r.created_by_role, r.created_by_title, r.created_at, r.updated_at
FROM hook_rules r
LEFT JOIN decisions d ON d.id = r.decision_id`

func scanHookRule(sc interface{ Scan(...any) error }) (HookRule, error) {
	var r HookRule
	var gte, hasWake int
	var actionsJSON, createdAt, updatedAt string
	err := sc.Scan(
		&r.ID, &r.HookID, &r.SortOrder, &r.EventType, &r.Level, &gte,
		&actionsJSON, &hasWake, &r.ApprovalState, &r.DecisionID, &r.DecisionCode,
		&r.CreatedBy, &r.CreatedByRole, &r.CreatedByTitle, &createdAt, &updatedAt,
	)
	if err != nil {
		return r, err
	}
	r.LevelGTE = gte != 0
	r.HasWake = hasWake != 0
	r.Actions = []string{}
	_ = json.Unmarshal([]byte(actionsJSON), &r.Actions)
	r.CreatedAt = parseTS(createdAt)
	r.UpdatedAt = parseTS(updatedAt)
	return r, nil
}

// ListHookRules 按顺序返回接收地址的全部规则。
func (s *Store) ListHookRules(ctx context.Context, hookID string) ([]HookRule, error) {
	rows, err := s.db.QueryContext(ctx, hookRuleSelect+` WHERE r.hook_id = ? ORDER BY r.sort_order ASC, r.created_at ASC`, hookID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []HookRule{}
	for rows.Next() {
		r, err := scanHookRule(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// ListHookRulesByHookIDs 批量读取多个接收地址的规则，返回 hook_id -> []HookRule。
func (s *Store) ListHookRulesByHookIDs(ctx context.Context, hookIDs []string) (map[string][]HookRule, error) {
	out := map[string][]HookRule{}
	if len(hookIDs) == 0 {
		return out, nil
	}
	args := make([]any, len(hookIDs))
	for i, id := range hookIDs {
		args[i] = id
	}
	rows, err := s.db.QueryContext(ctx, hookRuleSelect+` WHERE r.hook_id IN (`+placeholders(len(hookIDs))+`) ORDER BY r.sort_order ASC, r.created_at ASC`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		r, err := scanHookRule(rows)
		if err != nil {
			return nil, err
		}
		out[r.HookID] = append(out[r.HookID], r)
	}
	return out, rows.Err()
}

// ReplaceHookRules 原子替换一个接收地址的全部有序规则。
func (s *Store) ReplaceHookRules(ctx context.Context, hookID string, rules []HookRule) ([]HookRule, error) {
	now := time.Now().UTC()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM hook_rules WHERE hook_id = ?`, hookID); err != nil {
		return nil, err
	}
	for i, r := range rules {
		if r.ID == "" {
			r.ID = protocol.NewID()
		}
		r.HookID = hookID
		r.SortOrder = i
		if r.CreatedAt.IsZero() {
			r.CreatedAt = now
		}
		r.UpdatedAt = now
		r.HasWake = HookActionHasWake(r.Actions)
		actionsB, _ := json.Marshal(r.Actions)
		_, err := tx.ExecContext(ctx, `
			INSERT INTO hook_rules(
				id, hook_id, sort_order, event_type, level, level_gte,
				actions_json, has_wake, approval_state, decision_id,
				created_by, created_by_role, created_by_title, created_at, updated_at
			) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			r.ID, r.HookID, r.SortOrder, r.EventType, r.Level, boolInt(r.LevelGTE),
			string(actionsB), boolInt(r.HasWake), r.ApprovalState, r.DecisionID,
			r.CreatedBy, r.CreatedByRole, r.CreatedByTitle, ts(r.CreatedAt), ts(r.UpdatedAt),
		)
		if err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return s.ListHookRules(ctx, hookID)
}

// UpdateHookRulesApprovalByDecision 按审批决策 ID 批量更新关联唤醒规则的审批状态。
func (s *Store) UpdateHookRulesApprovalByDecision(ctx context.Context, decisionID, state string) (int64, error) {
	res, err := s.db.ExecContext(ctx, `UPDATE hook_rules SET approval_state = ?, updated_at = ? WHERE decision_id = ?`, state, ts(time.Now().UTC()), decisionID)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// HookRulesByDecision 查关联某条审批决策的所有规则。
func (s *Store) HookRulesByDecision(ctx context.Context, decisionID string) ([]HookRule, error) {
	rows, err := s.db.QueryContext(ctx, hookRuleSelect+` WHERE r.decision_id = ? ORDER BY r.sort_order ASC`, decisionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []HookRule{}
	for rows.Next() {
		r, err := scanHookRule(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// ---------- 外部事件 ----------

const hookEventSelect = `
SELECT e.id, e.seq, e.hook_id, COALESCE(h.slug, ''), COALESCE(h.name, ''),
	e.project_id, COALESCE(p.name, ''),
	e.event_type, e.level, e.level_index, e.level_count,
	e.title, e.body, e.dedup_key, e.correlation_id, e.source_user, e.extra_json,
	e.occurred_at, e.first_seen_at, e.last_seen_at, e.count,
	e.status,
	e.woke_summary, e.last_woke_at, e.logs_json, e.files_json,
	e.expires_at, e.files_expires_at, e.created_at, e.updated_at
FROM hook_events e
LEFT JOIN hooks h ON h.id = e.hook_id
LEFT JOIN projects p ON p.id = e.project_id`

func scanHookEvent(sc interface{ Scan(...any) error }) (HookEvent, error) {
	var e HookEvent
	var seq int
	var extraJSON, logsJSON, filesJSON string
	var occurredAt, firstSeen, lastSeen, lastWoke, expiresAt, filesExpires, createdAt, updatedAt string
	err := sc.Scan(
		&e.ID, &seq, &e.HookID, &e.HookSlug, &e.HookName,
		&e.ProjectID, &e.ProjectName,
		&e.EventType, &e.Level, &e.LevelIndex, &e.LevelCount,
		&e.Title, &e.Body, &e.DedupKey, &e.CorrelationID, &e.SourceUser, &extraJSON,
		&occurredAt, &firstSeen, &lastSeen, &e.Count,
		&e.Status,
		&e.WokeSummary, &lastWoke, &logsJSON, &filesJSON,
		&expiresAt, &filesExpires, &createdAt, &updatedAt,
	)
	if err != nil {
		return e, err
	}
	e.Code = fmt.Sprintf("E-%d", seq)
	e.ExternalData = true
	e.Extra = map[string]string{}
	_ = json.Unmarshal([]byte(extraJSON), &e.Extra)
	e.Logs = []HookEventLog{}
	_ = json.Unmarshal([]byte(logsJSON), &e.Logs)
	e.Files = []HookEventFile{}
	_ = json.Unmarshal([]byte(filesJSON), &e.Files)
	e.OccurredAt = parseTS(occurredAt)
	e.FirstSeenAt = parseTS(firstSeen)
	e.LastSeenAt = parseTS(lastSeen)
	e.LastWokeAt = optTS(lastWoke)
	e.ExpiresAt = parseTS(expiresAt)
	e.FilesExpiresAt = optTS(filesExpires)
	e.CreatedAt = parseTS(createdAt)
	e.UpdatedAt = parseTS(updatedAt)
	return e, nil
}

// ParseHookEventCode 解析 E-123 格式的事件编号。
func ParseHookEventCode(ref string) (int, bool) {
	ref = strings.TrimSpace(strings.ToUpper(ref))
	if !strings.HasPrefix(ref, "E-") {
		return 0, false
	}
	n, err := strconv.Atoi(strings.TrimPrefix(ref, "E-"))
	if err != nil || n <= 0 {
		return 0, false
	}
	return n, true
}

// CreateHookEvent 插入一条新外部事件，自动分配 E-<seq> 编号。
func (s *Store) CreateHookEvent(ctx context.Context, e HookEvent) (HookEvent, error) {
	if e.ID == "" {
		e.ID = protocol.NewID()
	}
	now := time.Now().UTC()
	if e.CreatedAt.IsZero() {
		e.CreatedAt = now
	}
	if e.OccurredAt.IsZero() {
		e.OccurredAt = now
	}
	if e.FirstSeenAt.IsZero() {
		e.FirstSeenAt = now
	}
	if e.LastSeenAt.IsZero() {
		e.LastSeenAt = now
	}
	if e.Count <= 0 {
		e.Count = 1
	}
	if e.Status == "" {
		e.Status = HookEvNew
	}
	e.UpdatedAt = now
	if e.Extra == nil {
		e.Extra = map[string]string{}
	}
	if e.Logs == nil {
		e.Logs = []HookEventLog{}
	}
	if e.Files == nil {
		e.Files = []HookEventFile{}
	}
	extraB, _ := json.Marshal(e.Extra)
	logsB, _ := json.Marshal(e.Logs)
	filesB, _ := json.Marshal(e.Files)

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return HookEvent{}, err
	}
	defer tx.Rollback()
	var seq int
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(seq), 0) + 1 FROM hook_events`).Scan(&seq); err != nil {
		return HookEvent{}, err
	}
	_, err = tx.ExecContext(ctx, `
		INSERT INTO hook_events(
			id, seq, hook_id, project_id, event_type, level, level_index, level_count,
			title, body, dedup_key, correlation_id, source_user, extra_json,
			occurred_at, first_seen_at, last_seen_at, count,
			status,
			woke_summary, last_woke_at, logs_json, files_json,
			expires_at, files_expires_at, created_at, updated_at
		) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		e.ID, seq, e.HookID, e.ProjectID, e.EventType, e.Level, e.LevelIndex, e.LevelCount,
		e.Title, e.Body, e.DedupKey, e.CorrelationID, e.SourceUser, string(extraB),
		ts(e.OccurredAt), ts(e.FirstSeenAt), ts(e.LastSeenAt), e.Count,
		e.Status,
		e.WokeSummary, hookTSPtr(e.LastWokeAt), string(logsB), string(filesB),
		ts(e.ExpiresAt), hookTSPtr(e.FilesExpiresAt), ts(e.CreatedAt), ts(e.UpdatedAt),
	)
	if err != nil {
		return HookEvent{}, err
	}
	if err := tx.Commit(); err != nil {
		return HookEvent{}, err
	}
	return s.GetHookEvent(ctx, e.ID)
}

// GetHookEvent 按 ID 或 E-x 编号查外部事件。
func (s *Store) GetHookEvent(ctx context.Context, ref string) (HookEvent, error) {
	var row *sql.Row
	if seq, ok := ParseHookEventCode(ref); ok {
		row = s.db.QueryRowContext(ctx, hookEventSelect+` WHERE e.seq = ?`, seq)
	} else {
		row = s.db.QueryRowContext(ctx, hookEventSelect+` WHERE e.id = ?`, strings.TrimSpace(ref))
	}
	e, err := scanHookEvent(row)
	if errors.Is(err, sql.ErrNoRows) {
		return e, ErrNotFound
	}
	return e, err
}

// FindHookEventByDedup 按 hook_id + dedup_key 查最新未过期的事件。
func (s *Store) FindHookEventByDedup(ctx context.Context, hookID, dedupKey string, now time.Time) (HookEvent, error) {
	if dedupKey == "" {
		return HookEvent{}, ErrNotFound
	}
	row := s.db.QueryRowContext(ctx, hookEventSelect+` WHERE e.hook_id = ? AND e.dedup_key = ? AND e.expires_at > ? ORDER BY e.last_seen_at DESC LIMIT 1`, hookID, dedupKey, ts(now))
	e, err := scanHookEvent(row)
	if errors.Is(err, sql.ErrNoRows) {
		return e, ErrNotFound
	}
	return e, err
}

// SaveHookEvent 更新外部事件（去重合并、分流结果、状态与关联需求）。
func (s *Store) SaveHookEvent(ctx context.Context, e HookEvent) (HookEvent, error) {
	e.UpdatedAt = time.Now().UTC()
	if e.Extra == nil {
		e.Extra = map[string]string{}
	}
	if e.Logs == nil {
		e.Logs = []HookEventLog{}
	}
	if e.Files == nil {
		e.Files = []HookEventFile{}
	}
	extraB, _ := json.Marshal(e.Extra)
	logsB, _ := json.Marshal(e.Logs)
	filesB, _ := json.Marshal(e.Files)
	res, err := s.db.ExecContext(ctx, `
		UPDATE hook_events SET
			level = ?, level_index = ?, level_count = ?,
			title = ?, body = ?, correlation_id = ?, source_user = ?, extra_json = ?,
			last_seen_at = ?, count = ?, status = ?,
			woke_summary = ?, last_woke_at = ?, logs_json = ?, files_json = ?,
			expires_at = ?, files_expires_at = ?, updated_at = ?
		WHERE id = ?`,
		e.Level, e.LevelIndex, e.LevelCount,
		e.Title, e.Body, e.CorrelationID, e.SourceUser, string(extraB),
		ts(e.LastSeenAt), e.Count, e.Status,
		e.WokeSummary, hookTSPtr(e.LastWokeAt), string(logsB), string(filesB),
		ts(e.ExpiresAt), hookTSPtr(e.FilesExpiresAt), ts(e.UpdatedAt),
		e.ID,
	)
	if err != nil {
		return HookEvent{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return HookEvent{}, ErrNotFound
	}
	return s.GetHookEvent(ctx, e.ID)
}

// ListHookEvents 按条件筛选外部事件（按最近时间倒序），返回事件列表与总数。
func (s *Store) ListHookEvents(ctx context.Context, f HookEventFilter) ([]HookEvent, int, error) {
	var conds []string
	var args []any
	if len(f.ProjectIDs) > 0 {
		conds = append(conds, `e.project_id IN (`+placeholders(len(f.ProjectIDs))+`)`)
		for _, pid := range f.ProjectIDs {
			args = append(args, pid)
		}
	}
	if f.HookID != "" {
		conds = append(conds, `e.hook_id = ?`)
		args = append(args, f.HookID)
	}
	if f.Source != "" {
		conds = append(conds, `h.slug = ?`)
		args = append(args, f.Source)
	}
	if f.EventType != "" {
		conds = append(conds, `e.event_type = ?`)
		args = append(args, f.EventType)
	}
	if f.Level != "" && !f.LevelGTE {
		conds = append(conds, `e.level = ?`)
		args = append(args, f.Level)
	}
	if f.Status != "" {
		conds = append(conds, `e.status = ?`)
		args = append(args, f.Status)
	}
	if f.Since != nil {
		conds = append(conds, `e.last_seen_at >= ?`)
		args = append(args, ts(*f.Since))
	}
	if f.Until != nil {
		conds = append(conds, `e.last_seen_at <= ?`)
		args = append(args, ts(*f.Until))
	}
	if q := strings.TrimSpace(f.Query); q != "" {
		if seq, ok := ParseHookEventCode(q); ok {
			conds = append(conds, `(e.seq = ? OR e.title LIKE ? OR e.body LIKE ?)`)
			like := "%" + q + "%"
			args = append(args, seq, like, like)
		} else {
			conds = append(conds, `(e.title LIKE ? OR e.body LIKE ? OR e.dedup_key LIKE ? OR e.correlation_id LIKE ?)`)
			like := "%" + q + "%"
			args = append(args, like, like, like, like)
		}
	}
	where := ""
	if len(conds) > 0 {
		where = " WHERE " + strings.Join(conds, " AND ")
	}
	// 当 LevelGTE 为真时，需要按各 hook 类型声明的级别顺序过滤（在 Go 层按结果过滤，避免跨 hook 级别名冲突）
	limit := f.Limit
	if limit <= 0 {
		limit = 100
	}
	if limit > 500 {
		limit = 500
	}
	offset := max(f.Offset, 0)

	if f.Level != "" && f.LevelGTE {
		rows, err := s.db.QueryContext(ctx, hookEventSelect+where+` ORDER BY e.last_seen_at DESC, e.seq DESC`, args...)
		if err != nil {
			return nil, 0, err
		}
		defer rows.Close()
		var all []HookEvent
		hooksCache := map[string]Hook{}
		for rows.Next() {
			e, err := scanHookEvent(rows)
			if err != nil {
				return nil, 0, err
			}
			hk, ok := hooksCache[e.HookID]
			if !ok {
				if h0, err := s.GetHook(ctx, e.HookID); err == nil {
					hk = h0
					hooksCache[e.HookID] = hk
				}
			}
			if hookEventLevelGTE(hk, e, f.Level) {
				all = append(all, e)
			}
		}
		if err := rows.Err(); err != nil {
			return nil, 0, err
		}
		total := len(all)
		if offset >= total {
			return []HookEvent{}, total, nil
		}
		end := min(offset+limit, total)
		return all[offset:end], total, nil
	}

	var total int
	countQ := `SELECT COUNT(*) FROM hook_events e LEFT JOIN hooks h ON h.id = e.hook_id` + where
	if err := s.db.QueryRowContext(ctx, countQ, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	listArgs := append(slices.Clone(args), limit, offset)
	rows, err := s.db.QueryContext(ctx, hookEventSelect+where+` ORDER BY e.last_seen_at DESC, e.seq DESC LIMIT ? OFFSET ?`, listArgs...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []HookEvent{}
	for rows.Next() {
		e, err := scanHookEvent(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, e)
	}
	return out, total, rows.Err()
}

func hookEventLevelGTE(h Hook, e HookEvent, minLevel string) bool {
	if e.Level == minLevel {
		return true
	}
	t, ok := h.FindType(e.EventType)
	if !ok {
		return false
	}
	levels := t.EffectiveLevels()
	minIdx := slices.Index(levels, minLevel)
	evIdx := slices.Index(levels, e.Level)
	return minIdx >= 0 && evIdx >= 0 && evIdx <= minIdx
}

// HookTodayStats 返回每个接收地址今日收到的事件数与最近一条事件。
func (s *Store) HookTodayStats(ctx context.Context, hookIDs []string, dayStart time.Time) (todayReceived map[string]int, lastEvent map[string]HookEvent, err error) {
	todayReceived = map[string]int{}
	lastEvent = map[string]HookEvent{}
	if len(hookIDs) == 0 {
		return todayReceived, lastEvent, nil
	}
	in := placeholders(len(hookIDs))
	args := make([]any, 0, len(hookIDs)+1)
	for _, id := range hookIDs {
		args = append(args, id)
	}
	args = append(args, ts(dayStart))
	rows, err := s.db.QueryContext(ctx, `SELECT hook_id, COUNT(*) FROM hook_events WHERE hook_id IN (`+in+`) AND last_seen_at >= ? GROUP BY hook_id`, args...)
	if err != nil {
		return nil, nil, err
	}
	for rows.Next() {
		var hid string
		var n int
		if err := rows.Scan(&hid, &n); err != nil {
			rows.Close()
			return nil, nil, err
		}
		todayReceived[hid] = n
	}
	rows.Close()

	idArgs := make([]any, len(hookIDs))
	for i, id := range hookIDs {
		idArgs[i] = id
	}
	// 取每个 hook 最新一条事件
	lastQ := hookEventSelect + ` WHERE e.id IN (
		SELECT id FROM (
			SELECT id, ROW_NUMBER() OVER (PARTITION BY hook_id ORDER BY last_seen_at DESC, seq DESC) AS rn
			FROM hook_events WHERE hook_id IN (` + in + `)
		) WHERE rn = 1
	)`
	erows, err := s.db.QueryContext(ctx, lastQ, idArgs...)
	if err != nil {
		return nil, nil, err
	}
	defer erows.Close()
	for erows.Next() {
		ev, err := scanHookEvent(erows)
		if err != nil {
			return nil, nil, err
		}
		lastEvent[ev.HookID] = ev
	}
	return todayReceived, lastEvent, erows.Err()
}

// ---------- 拒收计数 ----------

// RecordHookRejection 累加一次拒收计数（按日、错误码与原因明细）。
func (s *Store) RecordHookRejection(ctx context.Context, hookID, code, reason string, now time.Time) error {
	if hookID == "" {
		return nil
	}
	day := now.UTC().Format("2006-01-02")
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO hook_rejections(hook_id, day, code, reason, count, updated_at)
		VALUES(?, ?, ?, ?, 1, ?)
		ON CONFLICT(hook_id, day, code, reason) DO UPDATE SET count = count + 1, updated_at = excluded.updated_at`,
		hookID, day, code, reason, ts(now),
	)
	return err
}

// HookTodayRejections 返回指定日期各接收地址的拒收明细。
func (s *Store) HookTodayRejections(ctx context.Context, hookIDs []string, day string) (map[string][]HookRejectStat, error) {
	out := map[string][]HookRejectStat{}
	if len(hookIDs) == 0 {
		return out, nil
	}
	args := make([]any, 0, len(hookIDs)+1)
	for _, id := range hookIDs {
		args = append(args, id)
	}
	args = append(args, day)
	rows, err := s.db.QueryContext(ctx, `
		SELECT hook_id, code, reason, count
		FROM hook_rejections
		WHERE hook_id IN (`+placeholders(len(hookIDs))+`) AND day = ?
		ORDER BY count DESC, code ASC`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var hid string
		var st HookRejectStat
		if err := rows.Scan(&hid, &st.Code, &st.Reason, &st.Count); err != nil {
			return nil, err
		}
		out[hid] = append(out[hid], st)
	}
	return out, rows.Err()
}

// ---------- 保留期清理 ----------

// PruneExpiredHookEvents 清理已过事件保留期的外部事件，返回被删事件所带附件的 file_id 列表及删掉的事件条数。
func (s *Store) PruneExpiredHookEvents(ctx context.Context, now time.Time) (deletedEvents int64, orphanFileIDs []string, err error) {
	nowS := ts(now)
	rows, err := s.db.QueryContext(ctx, `SELECT id, files_json FROM hook_events WHERE expires_at <= ?`, nowS)
	if err != nil {
		return 0, nil, err
	}
	var ids []string
	var candidateFiles []string
	for rows.Next() {
		var id, fj string
		if err := rows.Scan(&id, &fj); err != nil {
			rows.Close()
			return 0, nil, err
		}
		ids = append(ids, id)
		var fs []HookEventFile
		_ = json.Unmarshal([]byte(fj), &fs)
		for _, f := range fs {
			if !f.Expired && f.ID != "" {
				candidateFiles = append(candidateFiles, f.ID)
			}
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, nil, err
	}
	if len(ids) > 0 {
		args := make([]any, len(ids))
		for i, id := range ids {
			args[i] = id
		}
		res, err := s.db.ExecContext(ctx, `DELETE FROM hook_events WHERE id IN (`+placeholders(len(ids))+`)`, args...)
		if err != nil {
			return 0, nil, err
		}
		deletedEvents, _ = res.RowsAffected()
	}
	// 同时清理 90 天前的每日拒收计数
	oldDay := now.UTC().AddDate(0, 0, -90).Format("2006-01-02")
	_, _ = s.db.ExecContext(ctx, `DELETE FROM hook_rejections WHERE day < ?`, oldDay)

	for _, fid := range candidateFiles {
		inUse, err := s.isFileReferenced(ctx, fid)
		if err == nil && !inUse {
			orphanFileIDs = append(orphanFileIDs, fid)
		}
	}
	return deletedEvents, orphanFileIDs, nil
}

// PruneExpiredHookFiles 清理已过附件保留期（但事件尚未到期）的附件标记，返回可从磁盘删除的 file_id 列表。
func (s *Store) PruneExpiredHookFiles(ctx context.Context, now time.Time) (orphanFileIDs []string, err error) {
	nowS := ts(now)
	rows, err := s.db.QueryContext(ctx, `SELECT id, files_json FROM hook_events WHERE files_expires_at != '' AND files_expires_at <= ?`, nowS)
	if err != nil {
		return nil, err
	}
	type item struct {
		id string
		fs []HookEventFile
	}
	var items []item
	for rows.Next() {
		var id, fj string
		if err := rows.Scan(&id, &fj); err != nil {
			rows.Close()
			return nil, err
		}
		var fs []HookEventFile
		_ = json.Unmarshal([]byte(fj), &fs)
		items = append(items, item{id: id, fs: fs})
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var candidates []string
	for _, it := range items {
		changed := false
		for i := range it.fs {
			if !it.fs[i].Expired {
				it.fs[i].Expired = true
				changed = true
				if it.fs[i].ID != "" {
					candidates = append(candidates, it.fs[i].ID)
				}
			}
		}
		if changed {
			b, _ := json.Marshal(it.fs)
			_, err := s.db.ExecContext(ctx, `UPDATE hook_events SET files_json = ?, files_expires_at = '', updated_at = ? WHERE id = ?`, string(b), nowS, it.id)
			if err != nil {
				return nil, err
			}
		}
	}
	for _, fid := range candidates {
		inUse, err := s.isFileReferenced(ctx, fid)
		if err == nil && !inUse {
			orphanFileIDs = append(orphanFileIDs, fid)
		}
	}
	return orphanFileIDs, nil
}

// DeleteFile 删除 files 表中的附件记录（供清理到期附件用）。
func (s *Store) DeleteFile(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM files WHERE id = ?`, id)
	return err
}

// isFileReferenced 检查附件 ID 是否仍被需求、决策、证据、资源或其它未过期外部事件引用。
func (s *Store) isFileReferenced(ctx context.Context, fileID string) (bool, error) {
	like := "%" + fileID + "%"
	checks := []string{
		`SELECT 1 FROM requirements WHERE files LIKE ? LIMIT 1`,
		`SELECT 1 FROM decisions WHERE context_files LIKE ? OR answer_files LIKE ? OR option_files LIKE ? LIMIT 1`,
		`SELECT 1 FROM evidence WHERE files LIKE ? LIMIT 1`,
		`SELECT 1 FROM asset_versions WHERE file_id = ? OR previews LIKE ? LIMIT 1`,
		`SELECT 1 FROM hook_events WHERE files_json LIKE ? AND files_expires_at != '' LIMIT 1`,
	}
	for _, q := range checks {
		var dummy int
		var err error
		switch strings.Count(q, "?") {
		case 1:
			err = s.db.QueryRowContext(ctx, q, like).Scan(&dummy)
		case 2:
			err = s.db.QueryRowContext(ctx, q, fileID, like).Scan(&dummy)
		case 3:
			err = s.db.QueryRowContext(ctx, q, like, like, like).Scan(&dummy)
		}
		if err == nil {
			return true, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return false, err
		}
	}
	return false, nil
}

func placeholders(n int) string {
	if n <= 0 {
		return ""
	}
	return strings.Repeat("?,", n-1) + "?"
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// HookWaitSession 是正在等待外部事件的在线会话快照。
type HookWaitSession struct {
	Key        string
	Title      string
	ProjectID  string
	WaitOn     string
	Parked     bool
	StateSince time.Time
}

// ListHookWaitSessions 返回指定项目下（空则全部）正在等待 hook 事件的活跃会话。
func (s *Store) ListHookWaitSessions(ctx context.Context, projectIDs []string) ([]HookWaitSession, error) {
	q := `SELECT key, title, COALESCE(project_id, ''), wait_on, parked, state_since
		FROM sessions
		WHERE wait_on LIKE '%hook:%' AND done_at = '' AND state NOT IN (?, ?)
			AND retired_at = '' AND offline_at = ''`
	args := []any{StateEnded, StateLost}
	if len(projectIDs) > 0 {
		q += ` AND project_id IN (` + placeholders(len(projectIDs)) + `)`
		for _, id := range projectIDs {
			args = append(args, id)
		}
	}
	q += ` ORDER BY state_since ASC`
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []HookWaitSession{}
	for rows.Next() {
		var x HookWaitSession
		var parked int
		var since string
		if err := rows.Scan(&x.Key, &x.Title, &x.ProjectID, &x.WaitOn, &parked, &since); err != nil {
			return nil, err
		}
		x.Parked = parked != 0
		x.StateSince = parseTS(since)
		out = append(out, x)
	}
	return out, rows.Err()
}

// SpacePeerProjectIDs 返回与 projectID 共享至少一个工作空间的全部项目 ID（含自身）。
func (s *Store) SpacePeerProjectIDs(ctx context.Context, projectID string) ([]string, error) {
	if projectID == "" {
		return nil, nil
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT DISTINCT sp2.project_id
		FROM space_projects sp1
		JOIN space_projects sp2 ON sp1.space_id = sp2.space_id
		WHERE sp1.project_id = ?`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{projectID}
	for rows.Next() {
		var pid string
		if err := rows.Scan(&pid); err != nil {
			return nil, err
		}
		if pid != "" && !slices.Contains(out, pid) {
			out = append(out, pid)
		}
	}
	return out, rows.Err()
}
