package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/NekroAI/kitestring/internal/protocol"
)

// Device 是一台接入的设备。
type Device struct {
	ID            string                      `json:"id"`
	Name          string                      `json:"name"`
	Hostname      string                      `json:"hostname"`
	Platform      string                      `json:"platform"`
	Version       string                      `json:"version"`
	Revoked       bool                        `json:"revoked"`
	Online        bool                        `json:"online"`
	LastSeen      *time.Time                  `json:"last_seen,omitempty"`
	Accel         *protocol.DeviceAccel       `json:"accel,omitempty" doc:"设备上报的加速地址链路状态（R-554）；老版本 ks 未上报时省略"`
	RouteConfig   *protocol.DeviceRouteConfig `json:"route_config,omitempty" doc:"单设备线路设置（R-554）：自定义主地址与加速地址覆盖"`
	RouteStatus   *protocol.DeviceRouteStatus `json:"route_status,omitempty" doc:"设备上报的主地址当前值与未切换原因（R-554）"`
	SupportsRoute       bool                        `json:"supports_route" doc:"设备版本是否支持单设备线路设置（R-554）"`
	SupportsAutoSession bool                        `json:"supports_auto_session" doc:"设备版本是否支持工具检测与跨设备自动开会话（R-627）"`
	Tools               []protocol.DeviceToolInfo   `json:"tools,omitempty" doc:"设备最近一次上报的 CLI 工具安装与登录态快照（R-627）"`
	ToolConfig          *protocol.DeviceToolConfig  `json:"tool_config,omitempty" doc:"单设备的工具自动开启开关、手动登录标记与同时运行上限（R-627）"`
	ActiveAutoSessions  int                         `json:"active_auto_sessions" doc:"当前在该设备上由纸鸢开启且未结束的活跃会话数（R-627，Hub 动态填充）"`
	SupportsRexLaunch    bool                        `json:"supports_rex_launch" doc:"设备版本是否支持在 Rex 终端里开启 Claude Code / Codex"`
	SupportsRexInstall   bool                        `json:"supports_rex_install" doc:"设备版本是否支持从网页一键安装 Rex"`
	SupportsCodexRexOpts bool                        `json:"supports_codex_rex_opts" doc:"设备版本是否支持 Codex Rex 默认完整访问与自动压缩阈值配置"`
	SupportsDSHBridge    bool                        `json:"supports_dsh_bridge" doc:"设备版本是否支持 ks install dsh、DSH 状态检测与 Windows 本机回环通道"`
	Rex                  *protocol.RexInfo           `json:"rex,omitempty" doc:"设备最近一次上报的 Rex 准备情况；旧版设备或尚未上报时省略"`
	Harness             []protocol.HarnessStatus    `json:"harness,omitempty" doc:"按工具汇总的安装、登录、授权、启动方式与当前能否开启（Hub 动态计算，两个设置入口共用）"`
	AgyQuota            *protocol.AgyQuota          `json:"agy_quota,omitempty" doc:"设备最近一次上报的 Antigravity 剩余额度（R-626，Hub 内存中，不落库）；未上报时省略"`
	CreatedAt           time.Time                   `json:"created_at"`
}

const deviceCols = `id, name, hostname, platform, version, revoked, online, last_seen, accel, route_config, route_status, capabilities, tools_info, tools_config, rex_info, created_at`

func scanDevice(row interface{ Scan(...any) error }) (Device, error) {
	var d Device
	var lastSeen sql.NullString
	var accelRaw, routeCfgRaw, routeStRaw, capsRaw, toolsInfoRaw, toolsCfgRaw, rexRaw string
	var created string
	err := row.Scan(&d.ID, &d.Name, &d.Hostname, &d.Platform, &d.Version, &d.Revoked, &d.Online, &lastSeen, &accelRaw, &routeCfgRaw, &routeStRaw, &capsRaw, &toolsInfoRaw, &toolsCfgRaw, &rexRaw, &created)
	d.LastSeen = parseNullTS(lastSeen)
	d.CreatedAt = parseTS(created)
	if accelRaw != "" {
		var a protocol.DeviceAccel
		if json.Unmarshal([]byte(accelRaw), &a) == nil && a.State != "" {
			d.Accel = &a
		}
	}
	if routeCfgRaw != "" {
		var rc protocol.DeviceRouteConfig
		if json.Unmarshal([]byte(routeCfgRaw), &rc) == nil {
			if rc.AccelMode == "" {
				rc.AccelMode = protocol.DeviceAccelFollow
			}
			d.RouteConfig = &rc
		}
	}
	if routeStRaw != "" {
		var rs protocol.DeviceRouteStatus
		if json.Unmarshal([]byte(routeStRaw), &rs) == nil && (rs.HubURL != "" || rs.TargetMainURL != "" || rs.MainError != "") {
			d.RouteStatus = &rs
		}
	}
	if capsRaw != "" {
		var caps []string
		if json.Unmarshal([]byte(capsRaw), &caps) == nil {
			d.SupportsRoute = slices.Contains(caps, protocol.CapDeviceRoute)
			d.SupportsAutoSession = slices.Contains(caps, protocol.CapAutoSession)
			d.SupportsRexLaunch = slices.Contains(caps, protocol.CapRexLaunch)
			d.SupportsRexInstall = slices.Contains(caps, protocol.CapRexInstall)
			d.SupportsCodexRexOpts = slices.Contains(caps, protocol.CapCodexRexLaunchOpts)
			d.SupportsDSHBridge = slices.Contains(caps, protocol.CapDSHBridge)
		}
	}
	if toolsInfoRaw != "" {
		var ti []protocol.DeviceToolInfo
		if json.Unmarshal([]byte(toolsInfoRaw), &ti) == nil && len(ti) > 0 {
			d.Tools = ti
		}
	}
	if toolsCfgRaw != "" {
		var tc protocol.DeviceToolConfig
		if json.Unmarshal([]byte(toolsCfgRaw), &tc) == nil {
			d.ToolConfig = &tc
		}
	}
	if rexRaw != "" {
		var ri protocol.RexInfo
		if json.Unmarshal([]byte(rexRaw), &ri) == nil && ri.State != "" {
			d.Rex = &ri
		}
	}
	return d, err
}

func cleanDeviceMsg(s string) string {
	s = strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(s, "\r", " "), "\n", " "))
	r := []rune(s)
	if len(r) > 160 {
		return string(r[:160]) + "…"
	}
	return s
}

func encodeDeviceRouteConfig(rc protocol.DeviceRouteConfig) string {
	clean := protocol.DeviceRouteConfig{
		MainURL:   strings.TrimSuffix(strings.TrimSpace(rc.MainURL), "/"),
		AccelMode: strings.TrimSpace(rc.AccelMode),
		AccelURL:  strings.TrimSuffix(strings.TrimSpace(rc.AccelURL), "/"),
	}
	switch clean.AccelMode {
	case protocol.DeviceAccelCustom:
	case protocol.DeviceAccelOff:
		clean.AccelURL = ""
	default:
		clean.AccelMode = protocol.DeviceAccelFollow
		clean.AccelURL = ""
	}
	if clean.MainURL == "" && clean.AccelMode == protocol.DeviceAccelFollow {
		return ""
	}
	b, err := json.Marshal(clean)
	if err != nil {
		return ""
	}
	return string(b)
}

func encodeDeviceRouteStatus(rs *protocol.DeviceRouteStatus) string {
	if rs == nil {
		return ""
	}
	clean := protocol.DeviceRouteStatus{
		HubURL:        strings.TrimSuffix(strings.TrimSpace(rs.HubURL), "/"),
		TargetMainURL: strings.TrimSuffix(strings.TrimSpace(rs.TargetMainURL), "/"),
		MainError:     cleanDeviceMsg(rs.MainError),
	}
	if clean.HubURL == "" && clean.TargetMainURL == "" && clean.MainError == "" {
		return ""
	}
	b, err := json.Marshal(clean)
	if err != nil {
		return ""
	}
	return string(b)
}

func encodeCapabilities(caps []string) string {
	if len(caps) == 0 {
		return ""
	}
	clean := make([]string, 0, len(caps))
	for _, c := range caps {
		if c = strings.TrimSpace(c); c != "" && !slices.Contains(clean, c) {
			clean = append(clean, c)
		}
	}
	if len(clean) == 0 {
		return ""
	}
	b, err := json.Marshal(clean)
	if err != nil {
		return ""
	}
	return string(b)
}

func encodeDeviceAccel(a *protocol.DeviceAccel) string {
	if a == nil {
		return ""
	}
	st := strings.TrimSpace(a.State)
	switch st {
	case "on", "down", "off", "unknown":
	default:
		st = "unknown"
	}
	clean := protocol.DeviceAccel{State: st, RetryAt: a.RetryAt}
	if errMsg := strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(a.LastError, "\r", " "), "\n", " ")); errMsg != "" {
		r := []rune(errMsg)
		if len(r) > 160 {
			errMsg = string(r[:160]) + "…"
		}
		clean.LastError = errMsg
	}
	b, err := json.Marshal(clean)
	if err != nil {
		return ""
	}
	return string(b)
}

// CreateDevice 新建设备，tokenHash 为设备 token 的哈希。
func (s *Store) CreateDevice(ctx context.Context, name, tokenHash string) (Device, error) {
	id := protocol.NewID()
	_, err := s.db.ExecContext(ctx, `INSERT INTO devices(id, name, token_hash, created_at) VALUES(?, ?, ?, ?)`, id, name, tokenHash, now())
	if err != nil {
		return Device{}, err
	}
	return s.GetDevice(ctx, id)
}

// GetDevice 按 ID 读取设备。
func (s *Store) GetDevice(ctx context.Context, id string) (Device, error) {
	d, err := scanDevice(s.db.QueryRowContext(ctx, `SELECT `+deviceCols+` FROM devices WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return d, ErrNotFound
	}
	return d, err
}

// DeviceByToken 按 token 哈希读取未吊销的设备。
func (s *Store) DeviceByToken(ctx context.Context, tokenHash string) (Device, error) {
	d, err := scanDevice(s.db.QueryRowContext(ctx, `SELECT `+deviceCols+` FROM devices WHERE token_hash = ? AND revoked = 0`, tokenHash))
	if errors.Is(err, sql.ErrNoRows) {
		return d, ErrNotFound
	}
	return d, err
}

// ListDevices 列出全部设备。
func (s *Store) ListDevices(ctx context.Context) ([]Device, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+deviceCols+` FROM devices WHERE deleted = 0 ORDER BY created_at`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Device{}
	for rows.Next() {
		d, err := scanDevice(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// RevokeDevice 吊销设备 token。
func (s *Store) RevokeDevice(ctx context.Context, id string) error {
	res, err := s.db.ExecContext(ctx, `UPDATE devices SET revoked = 1, online = 0 WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// ErrDeviceActive 表示设备还没吊销，不能删除。
var ErrDeviceActive = errors.New("设备尚未吊销，先吊销再删除")

// DeleteDevice 删除已吊销的设备：从列表中隐藏并释放名称，历史会话、事件、需求关联全部保留。
// 不用物理删除：sessions.device_id 外键是 ON DELETE CASCADE，会连带删掉会话与需求关联。
// 旧行改名为「原名（已删除 xxxx）」，会话卡片上仍显示得出来源设备。
func (s *Store) DeleteDevice(ctx context.Context, id string) error {
	d, err := s.GetDevice(ctx, id)
	if err != nil {
		return err
	}
	if !d.Revoked {
		return ErrDeviceActive
	}
	short := id
	if len(short) > 6 {
		short = short[len(short)-6:]
	}
	_, err = s.db.ExecContext(ctx, `UPDATE devices SET deleted = 1, name = ? WHERE id = ? AND deleted = 0`, d.Name+"（已删除 "+short+"）", id)
	return err
}

// SetDeviceOnline 更新设备在线状态；hello 非空时同时更新设备信息、能力集、加速地址与主地址状态。
func (s *Store) SetDeviceOnline(ctx context.Context, id string, online bool, hello *protocol.Hello) error {
	if hello != nil {
		_, err := s.db.ExecContext(ctx, `UPDATE devices SET online = ?, last_seen = ?, hostname = ?, platform = ?, version = ?, accel = ?, route_status = ?, capabilities = ? WHERE id = ?`,
			online, now(), hello.Hostname, hello.Platform, hello.Version, encodeDeviceAccel(hello.Accel), encodeDeviceRouteStatus(hello.Route), encodeCapabilities(hello.Capabilities), id)
		return err
	}
	_, err := s.db.ExecContext(ctx, `UPDATE devices SET online = ?, last_seen = ? WHERE id = ?`, online, now(), id)
	return err
}

// SetDeviceAccel 更新设备上报的加速地址链路状态（R-554）。
func (s *Store) SetDeviceAccel(ctx context.Context, id string, accel *protocol.DeviceAccel) error {
	_, err := s.db.ExecContext(ctx, `UPDATE devices SET accel = ?, last_seen = ? WHERE id = ?`, encodeDeviceAccel(accel), now(), id)
	return err
}

// SetDeviceRouteConfig 更新用户在网页上为单台设备配置的线路设置（R-554），同时清掉旧的主地址未切换报错（保留当前上报的 hub_url）。
func (s *Store) SetDeviceRouteConfig(ctx context.Context, id string, cfg protocol.DeviceRouteConfig) error {
	d, err := s.GetDevice(ctx, id)
	if err != nil {
		return err
	}
	var nextStatus *protocol.DeviceRouteStatus
	if d.RouteStatus != nil && d.RouteStatus.HubURL != "" {
		nextStatus = &protocol.DeviceRouteStatus{HubURL: d.RouteStatus.HubURL}
	}
	_, err = s.db.ExecContext(ctx, `UPDATE devices SET route_config = ?, route_status = ? WHERE id = ?`, encodeDeviceRouteConfig(cfg), encodeDeviceRouteStatus(nextStatus), id)
	return err
}

// SetDeviceRouteStatus 更新设备上报的主地址当前值与未切换原因（R-554）。
func (s *Store) SetDeviceRouteStatus(ctx context.Context, id string, st *protocol.DeviceRouteStatus) error {
	_, err := s.db.ExecContext(ctx, `UPDATE devices SET route_status = ?, last_seen = ? WHERE id = ?`, encodeDeviceRouteStatus(st), now(), id)
	return err
}

// ResetOnline 在 Hub 启动时把所有设备置为离线。
func (s *Store) ResetOnline(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `UPDATE devices SET online = 0`)
	return err
}

// GetDeviceByName 按设备名（不区分大小写）查找未删除设备（R-627）。
func (s *Store) GetDeviceByName(ctx context.Context, name string) (Device, error) {
	d, err := scanDevice(s.db.QueryRowContext(ctx, `SELECT `+deviceCols+` FROM devices WHERE deleted = 0 AND LOWER(name) = LOWER(?)`, strings.TrimSpace(name)))
	if errors.Is(err, sql.ErrNoRows) {
		return d, ErrNotFound
	}
	return d, err
}

// SetDeviceToolsInfo 更新设备上报的 CLI 工具安装与登录态快照（R-627）。
func (s *Store) SetDeviceToolsInfo(ctx context.Context, id string, tools []protocol.DeviceToolInfo) error {
	clean := make([]protocol.DeviceToolInfo, 0, len(tools))
	for _, t := range tools {
		tool := strings.ToLower(strings.TrimSpace(t.Tool))
		if tool != protocol.ToolAgy && tool != protocol.ToolCodex && tool != protocol.ToolClaude && tool != protocol.ToolDSH {
			continue
		}
		t.Tool = tool
		t.Version = cleanDeviceMsg(t.Version)
		t.AuthNote = cleanDeviceMsg(t.AuthNote)
		if t.AuthState != protocol.AuthLoggedIn && t.AuthState != protocol.AuthLoggedOut {
			t.AuthState = protocol.AuthUnknown
		}
		if t.AuthSource == "" {
			t.AuthSource = protocol.AuthSourceAuto
		}
		clean = append(clean, t)
	}
	b, err := json.Marshal(clean)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `UPDATE devices SET tools_info = ?, last_seen = ? WHERE id = ?`, string(b), now(), id)
	return err
}

// SetDeviceToolConfig 保存单设备的工具开关、手动登录标记、启动方式与同时运行上限（R-627），整份替换。
// 网页设置改用 PatchDeviceToolConfig 按项合并，避免两个页面同时保存时互相覆盖；此函数留给旧接口。
func (s *Store) SetDeviceToolConfig(ctx context.Context, id string, cfg protocol.DeviceToolConfig) error {
	if _, err := s.GetDevice(ctx, id); err != nil {
		return err
	}
	clean := cleanToolConfig(cfg)
	b, err := json.Marshal(clean)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `UPDATE devices SET tools_config = ? WHERE id = ?`, string(b), id)
	return err
}

func cleanToolConfig(cfg protocol.DeviceToolConfig) protocol.DeviceToolConfig {
	clean := protocol.DeviceToolConfig{
		MaxConcurrent: protocol.EffectiveMaxConcurrent(&cfg),
		Tools:         map[string]protocol.ToolUserConfig{},
	}
	for k, tc := range cfg.Tools {
		tool := strings.ToLower(strings.TrimSpace(k))
		if tool != protocol.ToolAgy && tool != protocol.ToolCodex && tool != protocol.ToolClaude {
			continue
		}
		clean.Tools[tool] = cleanToolUserConfig(tool, tc)
	}
	return clean
}

func cleanToolUserConfig(tool string, tc protocol.ToolUserConfig) protocol.ToolUserConfig {
	var u protocol.ToolUserConfig
	if tc.AutoEnabled != nil {
		v := *tc.AutoEnabled
		u.AutoEnabled = &v
	}
	switch strings.TrimSpace(tc.ManualAuthState) {
	case protocol.AuthLoggedIn, protocol.AuthLoggedOut:
		u.ManualAuthState = strings.TrimSpace(tc.ManualAuthState)
	}
	if tool == protocol.ToolCodex {
		switch tc.LaunchMode {
		case protocol.LaunchRex, protocol.LaunchExec:
			u.LaunchMode = tc.LaunchMode
		}
		if tc.CodexFullAccess != nil {
			v := *tc.CodexFullAccess
			u.CodexFullAccess = &v
		}
		if protocol.ValidateCodexAutoCompactTokenLimit(tc.CodexAutoCompactTokenLimit) == nil && tc.CodexAutoCompactTokenLimit > 0 {
			u.CodexAutoCompactTokenLimit = tc.CodexAutoCompactTokenLimit
		}
	}
	if tool == protocol.ToolAgy && tc.AutoCompactEnabled != nil {
		v := *tc.AutoCompactEnabled
		u.AutoCompactEnabled = &v
	}
	return u
}

// ToolConfigPatch 是对单台设备单个工具（或设备并发上限）的按项修改；空字段表示不改。
type ToolConfigPatch struct {
	Tool                       string
	Auto                       string  // on | off | default（恢复该工具默认）
	ManualAuth                 string  // logged_in | logged_out | auto（恢复自动检测）
	LaunchMode                 string  // rex | exec
	AutoCompact                string  // on | off（仅 agy，默认关，R-904）
	CodexFullAccess            string  // on | off（仅 codex，默认关）
	CodexAutoCompactTokenLimit *string // nil 不改；"" 清空沿用本机默认；"250k" / "250000" 等由服务端解析（仅 codex）
	MaxConcurrent              int     // >0 时修改
}

// ErrBadToolPatch 表示按项修改里有不认识的取值。
var ErrBadToolPatch = errors.New("设置项取值不对")

// PatchDeviceToolConfig 只改动指定设备、指定工具的指定项，其余工具、并发上限与其他设备保持不变（事务内读改写）。
func (s *Store) PatchDeviceToolConfig(ctx context.Context, id string, p ToolConfigPatch) (protocol.DeviceToolConfig, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return protocol.DeviceToolConfig{}, err
	}
	defer tx.Rollback()
	var raw string
	if err := tx.QueryRowContext(ctx, `SELECT tools_config FROM devices WHERE id = ? AND deleted = 0`, id).Scan(&raw); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return protocol.DeviceToolConfig{}, ErrNotFound
		}
		return protocol.DeviceToolConfig{}, err
	}
	var cur protocol.DeviceToolConfig
	if raw != "" {
		_ = json.Unmarshal([]byte(raw), &cur)
	}
	if cur.Tools == nil {
		cur.Tools = map[string]protocol.ToolUserConfig{}
	}
	if p.MaxConcurrent != 0 {
		if p.MaxConcurrent < protocol.MinDeviceMaxConcurrent || p.MaxConcurrent > protocol.MaxDeviceMaxConcurrent {
			return protocol.DeviceToolConfig{}, ErrBadToolPatch
		}
		cur.MaxConcurrent = p.MaxConcurrent
	}
	tool := strings.ToLower(strings.TrimSpace(p.Tool))
	if p.Auto != "" || p.ManualAuth != "" || p.LaunchMode != "" || p.AutoCompact != "" || p.CodexFullAccess != "" || p.CodexAutoCompactTokenLimit != nil {
		if tool != protocol.ToolAgy && tool != protocol.ToolCodex && tool != protocol.ToolClaude {
			return protocol.DeviceToolConfig{}, ErrBadToolPatch
		}
		tc := cur.Tools[tool]
		switch p.Auto {
		case "":
		case "on":
			v := true
			tc.AutoEnabled = &v
		case "off":
			v := false
			tc.AutoEnabled = &v
		case "default":
			tc.AutoEnabled = nil
		default:
			return protocol.DeviceToolConfig{}, ErrBadToolPatch
		}
		switch p.ManualAuth {
		case "":
		case protocol.AuthLoggedIn, protocol.AuthLoggedOut:
			tc.ManualAuthState = p.ManualAuth
		case "auto":
			tc.ManualAuthState = ""
		default:
			return protocol.DeviceToolConfig{}, ErrBadToolPatch
		}
		if p.LaunchMode != "" {
			if !slices.Contains(protocol.LaunchModes(tool), p.LaunchMode) || tool == protocol.ToolAgy {
				return protocol.DeviceToolConfig{}, ErrBadToolPatch
			}
			if tool == protocol.ToolCodex {
				tc.LaunchMode = p.LaunchMode
			}
		}
		if p.AutoCompact != "" {
			if tool != protocol.ToolAgy {
				return protocol.DeviceToolConfig{}, ErrBadToolPatch
			}
			switch p.AutoCompact {
			case "on":
				v := true
				tc.AutoCompactEnabled = &v
			case "off":
				v := false
				tc.AutoCompactEnabled = &v
			default:
				return protocol.DeviceToolConfig{}, ErrBadToolPatch
			}
		}
		if p.CodexFullAccess != "" {
			if tool != protocol.ToolCodex {
				return protocol.DeviceToolConfig{}, ErrBadToolPatch
			}
			switch p.CodexFullAccess {
			case "on":
				v := true
				tc.CodexFullAccess = &v
			case "off":
				v := false
				tc.CodexFullAccess = &v
			default:
				return protocol.DeviceToolConfig{}, ErrBadToolPatch
			}
		}
		if p.CodexAutoCompactTokenLimit != nil {
			if tool != protocol.ToolCodex {
				return protocol.DeviceToolConfig{}, ErrBadToolPatch
			}
			limit, perr := protocol.ParseCodexAutoCompactTokenLimit(*p.CodexAutoCompactTokenLimit)
			if perr != nil {
				return protocol.DeviceToolConfig{}, perr
			}
			tc.CodexAutoCompactTokenLimit = limit
		}
		cur.Tools[tool] = tc
	}
	clean := cleanToolConfig(cur)
	if cur.MaxConcurrent == 0 {
		clean.MaxConcurrent = 0 // 没设过就仍沿用默认，不把默认值写死
	}
	b, err := json.Marshal(clean)
	if err != nil {
		return protocol.DeviceToolConfig{}, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE devices SET tools_config = ? WHERE id = ?`, string(b), id); err != nil {
		return protocol.DeviceToolConfig{}, err
	}
	return clean, tx.Commit()
}

// SetDeviceRex 更新设备上报的 Rex 准备情况（覆盖式）。只存状态、版本和简短原因。
func (s *Store) SetDeviceRex(ctx context.Context, id string, ri *protocol.RexInfo) error {
	raw := ""
	if ri != nil {
		clean := *ri
		clean.Version = cleanDeviceMsg(clean.Version)
		clean.Note = cleanDeviceMsg(clean.Note)
		switch clean.State {
		case protocol.RexNotInstalled, protocol.RexStopped, protocol.RexUnreachable, protocol.RexUnsupported, protocol.RexReady, protocol.RexInstalling:
		default:
			clean.State = protocol.RexUnreachable
		}
		if clean.Install != nil {
			in := *clean.Install
			in.Message = cleanDeviceMsg(in.Message)
			clean.Install = &in
		}
		if b, err := json.Marshal(clean); err == nil {
			raw = string(b)
		}
	}
	_, err := s.db.ExecContext(ctx, `UPDATE devices SET rex_info = ?, last_seen = ? WHERE id = ?`, raw, now(), id)
	return err
}
