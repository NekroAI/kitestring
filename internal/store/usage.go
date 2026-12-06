package store

import (
	"context"
	"database/sql"
	"fmt"
	"time"
)

// UsageHourRow 是 lane_token_hours 的一行汇总（用于用量统计页多维聚合，R-422）。
type UsageHourRow struct {
	SessionKey string
	AgentID    string
	Model      string
	Minute     int64
	DeviceID   string
	In         int64
	CW         int64
	CW1h       int64
	CR         int64
	Out        int64
	N          int
}

// UsageColdRow 是 lane_colds 的一行记录（用于缓存未命中归因诊断，R-422）。
type UsageColdRow struct {
	SessionKey string
	AgentID    string
	At         int64
	DeviceID   string
	Model      string
	Tokens     int64
	Cause      string
	IdleMin    int
	PrevModel  string
}

// UsageSessionInfo 是聚合用量所需的会话元数据。
type UsageSessionInfo struct {
	Key          string
	Title        string
	Tool         string
	Profile      string
	Role         string
	LastRole     string // 现在没有身份时，记录里这个会话最后一次带的身份（R-649）：改需求状态、发消息 / 提决策、写交接、接任时存的快照
	DeviceID     string
	ProjectID    string
	ProjectName  string
	Turns        int
	LastActiveAt time.Time
}

// UsageReqLink 记录会话与需求的关联及其时间，用于按时间归属需求用量。
type UsageReqLink struct {
	SessionKey string
	ReqID      string
	ReqCode    string
	ReqTitle   string
	LinkedMs   int64
}

// UsageDeviceInfo 是设备筛选与展示所需的精简设备信息。
type UsageDeviceInfo struct {
	ID      string
	Name    string
	Online  bool
	Revoked bool
}

// UsageProjectInfo 是项目筛选与展示所需的精简项目信息。
type UsageProjectInfo struct {
	ID   string
	Name string
}

// UsageAgentInfo 是子任务统计所需的子任务元数据（R-649）：名单里的名字与起止时间，加上 daemon 读出的派发信息。
// 名单里没有的（超过保留期、或别的设备还没升级）HasLane 为假；没读到派发信息的 HasMeta 为假，相应字段为空。
type UsageAgentInfo struct {
	SessionKey string
	AgentID    string
	HasLane    bool
	Label      string
	Type       string
	StartedMs  int64
	EndedMs    *int64
	HasMeta    bool
	Pick       string // set / inherit / 空（没有记录）
	PickModel  string
	Tier       string
	Reason     string
}

// UsageAgentKey 是 UsageSnapshot.Agents 的键。
func UsageAgentKey(sessionKey, agentID string) string { return sessionKey + "\x00" + agentID }

// UsageSnapshot 是一次用量统计查询所需的原始明细与关联元数据。
type UsageSnapshot struct {
	Hours    []UsageHourRow
	Colds    []UsageColdRow
	Sessions map[string]UsageSessionInfo
	ReqLinks map[string][]UsageReqLink // session_key -> 按 linked_at 升序排列
	Devices  map[string]UsageDeviceInfo
	Projects map[string]UsageProjectInfo
	Agents   map[string]UsageAgentInfo // UsageAgentKey(会话键, 子任务编号) -> 子任务元数据（R-649）
}

// UsageData 读取 [fromMin, toMin) 时间窗口内的小时级用量、冷启动记录以及关联的会话 / 设备 / 项目 / 需求元数据。
func (s *Store) UsageData(ctx context.Context, fromMin, toMin int64) (*UsageSnapshot, error) {
	snap := &UsageSnapshot{
		Sessions: map[string]UsageSessionInfo{},
		ReqLinks: map[string][]UsageReqLink{},
		Devices:  map[string]UsageDeviceInfo{},
		Projects: map[string]UsageProjectInfo{},
		Agents:   map[string]UsageAgentInfo{},
	}

	// lane_token_hours 按整点存储；fromHour 向下对齐到整点，确保跨半小时时区也能覆盖边界。
	// fromMin <= 0 表示查询全部历史累计数据（R-423）。
	fromHour := int64(0)
	if fromMin > 0 {
		fromHour = fromMin / 60 * 60
	}
	rows, err := s.db.QueryContext(ctx, `SELECT session_key, agent_id, model, minute, device_id, inp, cw, cw1h, cr, out, n
		FROM lane_token_hours WHERE minute >= ? AND minute < ? ORDER BY minute`, fromHour, toMin)
	if err != nil {
		return nil, err
	}
	sessKeys := map[string]bool{}
	for rows.Next() {
		var r UsageHourRow
		if err := rows.Scan(&r.SessionKey, &r.AgentID, &r.Model, &r.Minute, &r.DeviceID, &r.In, &r.CW, &r.CW1h, &r.CR, &r.Out, &r.N); err != nil {
			rows.Close()
			return nil, err
		}
		if fromMin > 0 && r.Minute+60 <= fromMin {
			continue
		}
		snap.Hours = append(snap.Hours, r)
		sessKeys[r.SessionKey] = true
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	fromColdMs := int64(0)
	if fromMin > 0 {
		fromColdMs = fromMin * 60000
	}
	crows, err := s.db.QueryContext(ctx, `SELECT session_key, agent_id, at_ms, device_id, model, tokens, cause, idle_min, prev_model
		FROM lane_colds WHERE at_ms >= ? AND at_ms < ? ORDER BY at_ms`, fromColdMs, toMin*60000)
	if err != nil {
		return nil, err
	}
	for crows.Next() {
		var c UsageColdRow
		if err := crows.Scan(&c.SessionKey, &c.AgentID, &c.At, &c.DeviceID, &c.Model, &c.Tokens, &c.Cause, &c.IdleMin, &c.PrevModel); err != nil {
			crows.Close()
			return nil, err
		}
		snap.Colds = append(snap.Colds, c)
		sessKeys[c.SessionKey] = true
	}
	crows.Close()
	if err := crows.Err(); err != nil {
		return nil, err
	}

	// 设备列表
	drows, err := s.db.QueryContext(ctx, `SELECT id, name, online, revoked FROM devices WHERE deleted = 0 ORDER BY name`)
	if err != nil {
		return nil, err
	}
	for drows.Next() {
		var d UsageDeviceInfo
		var online, revoked int
		if err := drows.Scan(&d.ID, &d.Name, &online, &revoked); err != nil {
			drows.Close()
			return nil, err
		}
		d.Online = online != 0
		d.Revoked = revoked != 0
		snap.Devices[d.ID] = d
	}
	drows.Close()
	if err := drows.Err(); err != nil {
		return nil, err
	}

	// 项目列表
	prows, err := s.db.QueryContext(ctx, `SELECT id, name FROM projects WHERE hidden = 0 ORDER BY name`)
	if err != nil {
		return nil, err
	}
	for prows.Next() {
		var p UsageProjectInfo
		if err := prows.Scan(&p.ID, &p.Name); err != nil {
			prows.Close()
			return nil, err
		}
		snap.Projects[p.ID] = p
	}
	prows.Close()
	if err := prows.Err(); err != nil {
		return nil, err
	}

	if len(sessKeys) == 0 {
		return snap, nil
	}

	// 会话元数据
	srows, err := s.db.QueryContext(ctx, `SELECT s.key, CASE WHEN s.name <> '' THEN s.name ELSE s.title END, s.tool, s.profile, s.role, s.device_id,
		COALESCE(s.project_id, ''), COALESCE(p.name, ''), s.turns, s.last_active_at
		FROM sessions s LEFT JOIN projects p ON p.id = s.project_id`)
	if err != nil {
		return nil, err
	}
	for srows.Next() {
		var x UsageSessionInfo
		var active sql.NullString
		if err := srows.Scan(&x.Key, &x.Title, &x.Tool, &x.Profile, &x.Role, &x.DeviceID, &x.ProjectID, &x.ProjectName, &x.Turns, &active); err != nil {
			srows.Close()
			return nil, err
		}
		if !sessKeys[x.Key] {
			continue
		}
		if active.Valid {
			x.LastActiveAt = parseTS(active.String)
		}
		snap.Sessions[x.Key] = x
		if x.ProjectID != "" && x.ProjectName != "" {
			if _, ok := snap.Projects[x.ProjectID]; !ok {
				snap.Projects[x.ProjectID] = UsageProjectInfo{ID: x.ProjectID, Name: x.ProjectName}
			}
		}
	}
	srows.Close()
	if err := srows.Err(); err != nil {
		return nil, err
	}

	// 会话关联的需求（按关联时间升序）
	rrows, err := s.db.QueryContext(ctx, `SELECT rs.session_key, r.id, r.seq, r.title, rs.linked_at
		FROM requirement_sessions rs JOIN requirements r ON r.id = rs.requirement_id
		ORDER BY rs.session_key, rs.linked_at ASC`)
	if err != nil {
		return nil, err
	}
	for rrows.Next() {
		var l UsageReqLink
		var seq int
		var linkedAt string
		if err := rrows.Scan(&l.SessionKey, &l.ReqID, &seq, &l.ReqTitle, &linkedAt); err != nil {
			rrows.Close()
			return nil, err
		}
		if !sessKeys[l.SessionKey] {
			continue
		}
		l.ReqCode = fmt.Sprintf("R-%d", seq)
		if t := parseTS(linkedAt); !t.IsZero() {
			l.LinkedMs = t.UnixMilli()
		}
		snap.ReqLinks[l.SessionKey] = append(snap.ReqLinks[l.SessionKey], l)
	}
	rrows.Close()
	if err := rrows.Err(); err != nil {
		return nil, err
	}
	if err := s.usageAgents(ctx, snap); err != nil {
		return nil, err
	}
	if err := s.usageLastRoles(ctx, snap); err != nil {
		return nil, err
	}
	return snap, nil
}

// usageLastRoles 给现在没有身份的会话（结束或被接任后身份会清掉）补上记录里最后一次带的身份（R-649）。
// 只读明确存下的身份快照：改需求状态、团队消息 / 决策的发出方身份、写交接、接任；都没有的留空。
func (s *Store) usageLastRoles(ctx context.Context, snap *UsageSnapshot) error {
	need := false
	for _, x := range snap.Sessions {
		if x.Role == "" {
			need = true
			break
		}
	}
	if !need {
		return nil
	}
	rows, err := s.db.QueryContext(ctx, `SELECT k, role, at FROM (
		SELECT session_key AS k, role, at FROM status_changes WHERE role <> '' AND session_key <> ''
		UNION ALL SELECT assigned_by, from_role, created_at FROM decisions WHERE from_role <> '' AND assigned_by <> ''
		UNION ALL SELECT from_session, role, written_at FROM handoffs WHERE from_session <> '' AND role <> ''
		UNION ALL SELECT taken_by, role, taken_at FROM handoffs WHERE taken_by <> '' AND taken_at IS NOT NULL AND role <> '')`)
	if err != nil {
		return err
	}
	defer rows.Close()
	latest := map[string]time.Time{}
	for rows.Next() {
		var k, role string
		var at sql.NullString
		if err := rows.Scan(&k, &role, &at); err != nil {
			return err
		}
		x, ok := snap.Sessions[k]
		if !ok || x.Role != "" {
			continue
		}
		t := parseTS(at.String)
		if prev, seen := latest[k]; seen && !t.After(prev) {
			continue
		}
		latest[k] = t
		x.LastRole = role
		snap.Sessions[k] = x
	}
	return rows.Err()
}

// usageAgents 读时间窗内有用量的子任务的名单信息与派发信息（R-649）。
func (s *Store) usageAgents(ctx context.Context, snap *UsageSnapshot) error {
	want := map[string]bool{}
	for _, r := range snap.Hours {
		if r.AgentID != "" {
			want[UsageAgentKey(r.SessionKey, r.AgentID)] = true
		}
	}
	if len(want) == 0 {
		return nil
	}
	arows, err := s.db.QueryContext(ctx, `SELECT session_key, agent_id, label, agent_type, started_ms, ended_ms FROM lane_agents`)
	if err != nil {
		return err
	}
	for arows.Next() {
		var a UsageAgentInfo
		var end sql.NullInt64
		if err := arows.Scan(&a.SessionKey, &a.AgentID, &a.Label, &a.Type, &a.StartedMs, &end); err != nil {
			arows.Close()
			return err
		}
		k := UsageAgentKey(a.SessionKey, a.AgentID)
		if !want[k] {
			continue
		}
		a.HasLane = true
		if end.Valid {
			v := end.Int64
			a.EndedMs = &v
		}
		snap.Agents[k] = a
	}
	arows.Close()
	if err := arows.Err(); err != nil {
		return err
	}
	mrows, err := s.db.QueryContext(ctx, `SELECT session_key, agent_id, label, agent_type, pick, model, tier, reason FROM lane_agent_meta`)
	if err != nil {
		return err
	}
	defer mrows.Close()
	for mrows.Next() {
		var key, agent, label, typ, pick, model, tier, reason string
		if err := mrows.Scan(&key, &agent, &label, &typ, &pick, &model, &tier, &reason); err != nil {
			return err
		}
		k := UsageAgentKey(key, agent)
		if !want[k] {
			continue
		}
		a := snap.Agents[k]
		a.SessionKey, a.AgentID = key, agent
		a.HasMeta = true
		a.Pick, a.PickModel, a.Tier, a.Reason = pick, model, tier, reason
		if label != "" {
			a.Label = label // 派发时写的任务名比名单里从任务说明截的第一句准
		}
		if a.Type == "" {
			a.Type = typ
		}
		snap.Agents[k] = a
	}
	return mrows.Err()
}
