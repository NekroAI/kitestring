// Package store 是 Hub 的 SQLite 持久层。只用标准 SQL 与 database/sql，便于将来切换 Postgres（D12）。
package store

import (
	"context"
	"database/sql"
	_ "embed"
	"errors"
	"fmt"
	"time"

	_ "modernc.org/sqlite"
)

//go:embed schema.sql
var schema string

// ErrNotFound 表示记录不存在。
var ErrNotFound = errors.New("记录不存在")

// Store 封装数据库连接。
type Store struct {
	db   *dbx     // 写走单连接、读走只读连接池（R-374）
	slow *slowLog // 慢操作日志（R-374）
	// OnRequestVoided：改状态申请因需求状态被改动而自动作废后调用（R-188），hub 用它把结果送回申请方。
	OnRequestVoided func(ids []string)
	// OnWaitSettled：需求变为已完成、或决策被答复后调用（R-269），参数是它的编号（R-x / D-x）；hub 用它解除在等它的受阻需求。
	OnWaitSettled func(code string)
}

// Open 打开（必要时创建）数据库并应用结构。
func Open(path string) (*Store, error) {
	// cache_size：每个连接 8MB 页缓存（默认 2MB 装不下常用表，查询反复从文件读页，R-374）
	dsn := fmt.Sprintf("file:%s?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)&_pragma=synchronous(NORMAL)&_pragma=cache_size(-8000)", path)
	probe, err := sql.Open("sqlite", "")
	if err != nil {
		return nil, err
	}
	drv := probe.Driver()
	probe.Close()
	slow := &slowLog{}
	db := sql.OpenDB(&timedConnector{dsn: dsn, drv: drv, slow: slow})
	// SQLite 单写者：写只用一个连接，避免写锁竞争；读另开只读连接（见 dbx.go，R-374）。
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, fmt.Errorf("应用数据库结构失败：%w", err)
	}
	if err := migrate(db); err != nil {
		db.Close()
		return nil, fmt.Errorf("数据库迁移失败：%w", err)
	}
	// 补列之后才能建的索引（老库的列由 migrate 补上）
	for _, ix := range []string{
		`CREATE UNIQUE INDEX IF NOT EXISTS secrets_seq ON secrets(seq)`,
		// 需求列表每条需求都按 requirement_id 查决策（待答数、最近一次放行），没有索引时整表扫描（R-374）
		`CREATE INDEX IF NOT EXISTS decisions_req ON decisions(requirement_id, kind)`,
		// 需求的证据、计划页每条需求的最新证据都按 requirement_id 查，没有索引时每次整表扫证据（R-382）
		`CREATE INDEX IF NOT EXISTS evidence_req ON evidence(requirement_id, created_at)`,
		// 授权窗口的代答计数按 proxy_by 查决策，没有索引时每个窗口整表扫一遍（R-382）
		`CREATE INDEX IF NOT EXISTS decisions_proxy ON decisions(proxy_by, proxy_at)`,
		// 泳道补找工具调用的开始（PreToolStart）按 tool_use_id 直接定位，不再把一天里的调用逐条 LIKE（R-382）。
		// 只收 PreToolUse；表达式要和 PreToolStart 里的一字不差，查询才用得上
		`CREATE INDEX IF NOT EXISTS events_tooluse ON events(session_key, json_extract(payload, '$.tool_use_id'), time) WHERE name = 'PreToolUse'`,
		`CREATE INDEX IF NOT EXISTS assets_uid ON assets(project_id, uid)`,
		`CREATE INDEX IF NOT EXISTS assets_parent ON assets(parent_id) WHERE parent_id != ''`,
		`CREATE INDEX IF NOT EXISTS assets_superseded ON assets(superseded_by) WHERE superseded_by != ''`,
		// 通讯页按项目算最近消息时间、详情抽屉查回复链（R-424）
		`CREATE INDEX IF NOT EXISTS decisions_project_tell ON decisions(project_id, kind, created_at)`,
		`CREATE INDEX IF NOT EXISTS decisions_reply_to ON decisions(reply_to) WHERE reply_to != ''`,
		// 换班指令防打断确认与超时兜底反查（R-438）
		`CREATE INDEX IF NOT EXISTS relay_auths_confirm ON relay_auths(confirm_decision_id) WHERE confirm_decision_id != ''`,
		`CREATE INDEX IF NOT EXISTS relay_auths_timeout ON relay_auths(timeout_decision_id) WHERE timeout_decision_id != ''`,
		// 统一会话工作区网页消息客户端请求幂等去重（R-905）
		`CREATE UNIQUE INDEX IF NOT EXISTS decisions_client_req ON decisions(session_key, client_req_id) WHERE client_req_id != ''`,
		// S10：工作区摘要与未读统计按会话+阶段/类型+时间范围直接定位，避免扫描整表长正文
		`CREATE INDEX IF NOT EXISTS turn_messages_session_phase ON turn_messages(session_key, phase, at, seq)`,
		`CREATE INDEX IF NOT EXISTS decisions_session_kind_created ON decisions(session_key, kind, created_at) WHERE withdrawn_at = ''`,
		`CREATE INDEX IF NOT EXISTS decisions_session_pending ON decisions(session_key, kind, status, created_at) WHERE status = 'pending'`,
	} {
		if _, err := db.Exec(ix); err != nil {
			db.Close()
			return nil, fmt.Errorf("建索引失败：%w", err)
		}
	}
	if err := backfillLanes(db); err != nil { // 泳道时间线（R-205）：旧库从事件记录补出历史分钟
		db.Close()
		return nil, fmt.Errorf("补录泳道时间线失败：%w", err)
	}
	if err := ensureChangeTriggers(db); err != nil { // 增量变更日志触发器（R-536）
		db.Close()
		return nil, fmt.Errorf("初始化增量变更触发器失败：%w", err)
	}
	rd := sql.OpenDB(&timedConnector{dsn: dsn + "&_pragma=query_only(1)", drv: drv, slow: slow})
	rd.SetMaxOpenConns(readConns)
	rd.SetMaxIdleConns(readConns)
	return &Store{db: &dbx{w: db, r: rd}, slow: slow}, nil
}

// addedColumns 是建表之后新增的列：旧数据库按需补齐（CREATE TABLE IF NOT EXISTS 不会改已有表）。
var addedColumns = []struct{ table, column, ddl string }{
	{"sessions", "state_since", "TEXT NOT NULL DEFAULT ''"},
	{"sessions", "turns", "INTEGER NOT NULL DEFAULT 0"},
	{"sessions", "turn_tools", "INTEGER NOT NULL DEFAULT 0"},
	{"sessions", "last_tool", "TEXT NOT NULL DEFAULT ''"},
	{"sessions", "last_tool_at", "TEXT NOT NULL DEFAULT ''"},
	{"sessions", "subagents", "INTEGER NOT NULL DEFAULT 0"},
	{"sessions", "perm_mode", "TEXT NOT NULL DEFAULT ''"},
	{"sessions", "compactions", "INTEGER NOT NULL DEFAULT 0"},
	{"sessions", "worktree", "INTEGER NOT NULL DEFAULT 0"},
	{"sessions", "title", "TEXT NOT NULL DEFAULT ''"},
	{"sessions", "phase", "TEXT NOT NULL DEFAULT ''"},
	{"sessions", "digest_done", "TEXT NOT NULL DEFAULT ''"},
	{"sessions", "digest_ask", "TEXT NOT NULL DEFAULT ''"},
	{"sessions", "instance", "TEXT NOT NULL DEFAULT ''"},
	{"sessions", "prev_instance", "TEXT NOT NULL DEFAULT ''"},
	{"sessions", "done_at", "TEXT NOT NULL DEFAULT ''"},
	{"sessions", "parked", "INTEGER NOT NULL DEFAULT 0"},
	{"decisions", "option_files", "TEXT NOT NULL DEFAULT '[]'"},
	{"requirements", "kind", "TEXT NOT NULL DEFAULT ''"},
	{"decisions", "approval", "INTEGER NOT NULL DEFAULT 0"},
	{"decisions", "context_files", "TEXT NOT NULL DEFAULT '[]'"},
	{"decisions", "short_title", "TEXT NOT NULL DEFAULT ''"},
	{"decisions", "kind", "TEXT NOT NULL DEFAULT 'decision'"},
	{"decisions", "answer_files", "TEXT NOT NULL DEFAULT '[]'"},
	{"requirements", "files", "TEXT NOT NULL DEFAULT '[]'"},
	{"evidence", "files", "TEXT NOT NULL DEFAULT '[]'"},
	{"requirements", "stage_id", "TEXT REFERENCES plan_stages(id) ON DELETE SET NULL"},
	{"decisions", "plan_id", "TEXT REFERENCES plans(id) ON DELETE SET NULL"},
	{"requirements", "offered_to", "TEXT NOT NULL DEFAULT ''"},
	{"requirements", "offered_at", "TEXT NOT NULL DEFAULT ''"},
	{"projects", "auto_dispatch", "INTEGER NOT NULL DEFAULT 1"},
	{"projects", "hidden", "INTEGER NOT NULL DEFAULT 0"},
	{"sessions", "tools_stale", "TEXT NOT NULL DEFAULT ''"},
	{"sessions", "context_tokens", "INTEGER NOT NULL DEFAULT 0"},
	{"sessions", "context_max", "INTEGER NOT NULL DEFAULT 0"},
	{"sessions", "parked_until", "TEXT NOT NULL DEFAULT ''"},
	{"sessions", "role", "TEXT NOT NULL DEFAULT ''"},
	{"decisions", "assigned_by", "TEXT NOT NULL DEFAULT ''"},
	{"projects", "need_devs", "INTEGER NOT NULL DEFAULT 0"},
	{"projects", "need_reason", "TEXT NOT NULL DEFAULT ''"},
	{"projects", "need_at", "TEXT NOT NULL DEFAULT ''"},
	{"sessions", "last_reply", "TEXT NOT NULL DEFAULT ''"},
	{"sessions", "last_reply_at", "TEXT NOT NULL DEFAULT ''"},
	{"evidence", "payload", "TEXT NOT NULL DEFAULT ''"},
	{"decisions", "blocks", "TEXT NOT NULL DEFAULT ''"},
	{"plan_stages", "summary_blocks", "TEXT NOT NULL DEFAULT ''"},
	{"decisions", "points", "TEXT NOT NULL DEFAULT ''"},
	{"decisions", "summary", "TEXT NOT NULL DEFAULT ''"},
	{"projects", "brief", "TEXT NOT NULL DEFAULT ''"},
	{"projects", "brief_by", "TEXT NOT NULL DEFAULT ''"},
	{"projects", "brief_at", "TEXT NOT NULL DEFAULT ''"},
	{"decisions", "choices", "TEXT NOT NULL DEFAULT ''"},
	{"devices", "deleted", "INTEGER NOT NULL DEFAULT 0"},
	{"sessions", "reply_ask", "TEXT NOT NULL DEFAULT ''"},
	{"decisions", "close_reason", "TEXT NOT NULL DEFAULT ''"},
	{"decisions", "replaced_by", "TEXT NOT NULL DEFAULT ''"},
	{"decisions", "closed_by", "TEXT NOT NULL DEFAULT ''"},
	{"projects", "agent_release", "INTEGER NOT NULL DEFAULT 0"},
	{"projects", "commit_on_accept", "INTEGER NOT NULL DEFAULT 0"},
	{"projects", "model_policy", "TEXT NOT NULL DEFAULT ''"},
	{"sessions", "wait_on", "TEXT NOT NULL DEFAULT ''"},
	{"sessions", "tasks", "TEXT NOT NULL DEFAULT '[]'"},
	{"decisions", "risk", "TEXT NOT NULL DEFAULT ''"},
	{"decisions", "proxy_by", "TEXT NOT NULL DEFAULT ''"},
	{"decisions", "proxy_reason", "TEXT NOT NULL DEFAULT ''"},
	{"decisions", "proxy_risk", "TEXT NOT NULL DEFAULT ''"},
	{"decisions", "proxy_answer", "TEXT NOT NULL DEFAULT ''"},
	{"decisions", "proxy_at", "TEXT NOT NULL DEFAULT ''"},
	{"decisions", "overridden_at", "TEXT NOT NULL DEFAULT ''"},
	{"decisions", "from_decision", "TEXT NOT NULL DEFAULT ''"},
	{"decisions", "overturns", "INTEGER NOT NULL DEFAULT 0"},
	{"requirements", "from_decision", "TEXT NOT NULL DEFAULT ''"},
	{"decisions", "answer_reason", "TEXT NOT NULL DEFAULT ''"},
	{"status_changes", "reason_kind", "TEXT NOT NULL DEFAULT ''"},
	{"status_changes", "reason", "TEXT NOT NULL DEFAULT ''"},
	{"plans", "returned", "INTEGER NOT NULL DEFAULT 0"},
	{"decisions", "request_kind", "TEXT NOT NULL DEFAULT ''"},
	{"decisions", "request_count", "INTEGER NOT NULL DEFAULT 0"},
	{"decisions", "expires_at", "TEXT NOT NULL DEFAULT ''"},
	{"decisions", "timed_out", "INTEGER NOT NULL DEFAULT 0"},
	{"sessions", "background", "INTEGER NOT NULL DEFAULT 0"},
	{"decisions", "request_from", "TEXT NOT NULL DEFAULT ''"},
	{"decisions", "request_to", "TEXT NOT NULL DEFAULT ''"},
	{"decisions", "request_voided", "INTEGER NOT NULL DEFAULT 0"},
	{"evidence", "void_reason", "TEXT NOT NULL DEFAULT ''"},
	{"evidence", "voided_by", "TEXT NOT NULL DEFAULT ''"},
	{"evidence", "voided_role", "TEXT NOT NULL DEFAULT ''"},
	{"evidence", "voided_at", "TEXT NOT NULL DEFAULT ''"},
	// 会话标题快照（R-195）：动作发生时把会话当时的标题记下来，时间线显示当时的标题；旧数据为空
	{"status_changes", "session_title", "TEXT NOT NULL DEFAULT ''"},
	{"evidence", "session_title", "TEXT NOT NULL DEFAULT ''"},
	{"evidence", "role", "TEXT NOT NULL DEFAULT ''"},
	{"decisions", "by_title", "TEXT NOT NULL DEFAULT ''"},
	{"review_advice", "by_title", "TEXT NOT NULL DEFAULT ''"},
	{"review_advice", "by_role", "TEXT NOT NULL DEFAULT ''"},
	// 团队消息按身份寻址（R-191）：发消息时发送方的身份、发自哪个子任务（agent_id）、回复的是哪条团队消息（决策 ID）
	{"decisions", "from_role", "TEXT NOT NULL DEFAULT ''"},
	{"decisions", "from_agent", "TEXT NOT NULL DEFAULT ''"},
	{"decisions", "reply_to", "TEXT NOT NULL DEFAULT ''"},
	// 交接交出身份（R-224）：被新会话接任后不再挂 ks wait、不再被唤醒；重新声明身份时清除
	{"sessions", "retired_at", "TEXT NOT NULL DEFAULT ''"},
	// 待命超时（R-229）：开发会话待命超过项目设置的时长、手上没有排给它的需求时记下；指派 / 点名给它的消息 / 你给它发消息时清除
	{"sessions", "idle_at", "TEXT NOT NULL DEFAULT ''"},
	{"projects", "dev_idle_minutes", "INTEGER NOT NULL DEFAULT 0"},
	// 空等下线（R-272）：常驻会话连续空等的起点；累计超过项目设置的时长后写交接下线（offline_at），新会话接任时清除
	{"sessions", "idle_wait_since", "TEXT NOT NULL DEFAULT ''"},
	{"sessions", "offline_at", "TEXT NOT NULL DEFAULT ''"},
	// 停下（R-291）：用户在工作台上让会话停下的时间；同时记 offline_at，接任或重新声明身份时一并清除
	{"sessions", "stopped_at", "TEXT NOT NULL DEFAULT ''"},
	{"projects", "idle_offline_minutes", "INTEGER NOT NULL DEFAULT 0"},
	{"projects", "wait_max_minutes", "INTEGER NOT NULL DEFAULT 0"},
	// 状态只认明确记录（R-239）：等待类型、批准 / 拒绝、推荐选项存成字段，老数据补列时一次性回填
	{"sessions", "wait_kind", "TEXT NOT NULL DEFAULT ''"},
	// Claude 配置来源（R-240）：非默认 CLAUDE_CONFIG_DIR 的显示名、目录和启动命令
	{"sessions", "profile", "TEXT NOT NULL DEFAULT ''"},
	{"sessions", "profile_dir", "TEXT NOT NULL DEFAULT ''"},
	{"sessions", "launcher", "TEXT NOT NULL DEFAULT ''"},
	{"decisions", "verdict", "TEXT NOT NULL DEFAULT ''"},
	{"decisions", "rec_option", "INTEGER NOT NULL DEFAULT -1"},
	// 顶部简报的一句话结论和要先看的几条（R-212）
	{"morning_notes", "headline", "TEXT NOT NULL DEFAULT ''"},
	{"morning_notes", "look", "TEXT NOT NULL DEFAULT ''"},
	{"projects", "brief_headline", "TEXT NOT NULL DEFAULT ''"},
	{"projects", "brief_look", "TEXT NOT NULL DEFAULT ''"},
	// 暂时离开（R-210）：决策上标的硬规则类别；授权窗口属于哪次离开
	{"decisions", "hard", "TEXT NOT NULL DEFAULT ''"},
	{"grants", "away_id", "TEXT NOT NULL DEFAULT ''"},
	// 受阻指向（R-243）：受阻的需求在等哪条需求 / 决策（R-x / D-x）、为什么；离开受阻时清空
	{"requirements", "blocked_on", "TEXT NOT NULL DEFAULT ''"},
	{"requirements", "blocked_reason", "TEXT NOT NULL DEFAULT ''"},
	// 进行中停滞（R-243）：进行中的需求多久没动静、也没有会话在跑，就进「待处理」；0 按默认 2 小时
	{"projects", "stall_minutes", "INTEGER NOT NULL DEFAULT 0"},
	// 会话通信（R-249）：团队消息「只告知」改用明确的列（老数据按标题回填）；一次广播拆成每个收件人一行，用 broadcast_id 归组
	{"decisions", "fyi", "INTEGER NOT NULL DEFAULT 0"},
	{"decisions", "broadcast_id", "TEXT NOT NULL DEFAULT ''"},
	// 交接三栏（R-245）：做到一半的事沿用 doing；口头约定、注意事项是新的两栏。旧的 waiting / rules / next / notes 仍保留，老交接照样显示
	{"handoffs", "agreements", "TEXT NOT NULL DEFAULT ''"},
	{"handoffs", "caveats", "TEXT NOT NULL DEFAULT ''"},
	// 指派后未开始处理（R-278）：送达后多久没开始处理就再提醒一次、再过同样时长进「待处理」；0 按默认 10 分钟。
	// 需求上记下送达时间、提醒时间、进「待处理」的时间；状态一变或重新指派就清空
	{"projects", "start_nudge_minutes", "INTEGER NOT NULL DEFAULT 0"},
	{"requirements", "offer_delivered_at", "TEXT NOT NULL DEFAULT ''"},
	{"requirements", "offer_nudged_at", "TEXT NOT NULL DEFAULT ''"},
	{"requirements", "offer_overdue_at", "TEXT NOT NULL DEFAULT ''"},
	// 访客留言（R-281）：所有者放入需求的访客留言，记下来源（访客、分享、针对的对象、改写前的原话、附言），JSON
	{"decisions", "guest", "TEXT NOT NULL DEFAULT ''"},
	// 可交互原型（R-197）：证据、决策、决策选项挂的原型快照（JSON）
	{"evidence", "prototypes", "TEXT NOT NULL DEFAULT ''"},
	{"decisions", "prototypes", "TEXT NOT NULL DEFAULT ''"},
	{"decisions", "option_prototypes", "TEXT NOT NULL DEFAULT ''"},
	// 身份上下线通知（R-319）：这条团队消息说的是哪个会话、哪个身份下线；转送时据此注明「已由 X 接任」
	{"decisions", "about_key", "TEXT NOT NULL DEFAULT ''"},
	{"decisions", "about_role", "TEXT NOT NULL DEFAULT ''"},
	// 凭据授权 / 拒绝的附言（R-321）
	{"secret_logs", "note", "TEXT NOT NULL DEFAULT ''"},
	// 替换掉的旧值（R-325）：密文，只用来继续隐去已存记录里的旧值
	{"secrets", "retired", "TEXT NOT NULL DEFAULT ''"},
	// 凭据的稳定编号 S-<seq>（R-326）：老凭据按创建先后补上
	{"secrets", "seq", "INTEGER NOT NULL DEFAULT 0"},
	// 资源库分享（R-365）：下载开关、单个素材的版本上限、链接的权限档和下载次数、访客对素材的留言和上传、访客意见的来源
	{"shares", "allow_download", "INTEGER NOT NULL DEFAULT 0"},
	{"share_items", "cap", "INTEGER NOT NULL DEFAULT 0"},
	{"share_links", "perm", "TEXT NOT NULL DEFAULT 'comment'"},
	{"share_links", "downloads", "INTEGER NOT NULL DEFAULT 0"},
	{"share_links", "last_download_at", "TEXT NOT NULL DEFAULT ''"},
	{"share_comments", "asset_version", "INTEGER NOT NULL DEFAULT 0"},
	{"share_comments", "file_id", "TEXT NOT NULL DEFAULT ''"},
	{"share_comments", "placed_as", "TEXT NOT NULL DEFAULT ''"},
	{"share_comments", "result_ref", "TEXT NOT NULL DEFAULT ''"},
	{"asset_reviews", "via", "TEXT NOT NULL DEFAULT ''"},
	{"asset_reviews", "addend", "TEXT NOT NULL DEFAULT ''"},
	// 资源库以素材 id 为主（R-376）：asset.json 推送的稳定 id、多值批次、来源许可、变体原文；旧条目不动（uid 空、批次看 batch）
	{"assets", "uid", "TEXT NOT NULL DEFAULT ''"},
	{"assets", "batches", "TEXT NOT NULL DEFAULT '[]'"},
	{"asset_versions", "batches", "TEXT NOT NULL DEFAULT '[]'"},
	{"asset_versions", "source", "TEXT NOT NULL DEFAULT ''"},
	{"asset_versions", "license", "TEXT NOT NULL DEFAULT ''"},
	{"asset_versions", "variants", "TEXT NOT NULL DEFAULT ''"},
	// 只有 GLB、没有预览图的零件：网页把模型渲染成缩略图回传后记在这里（R-383），之后直接用
	{"asset_versions", "auto_thumb", "TEXT NOT NULL DEFAULT ''"},
	// 意见挂在模型动作的某一帧（R-392）：动作名、秒数、模型版本（JSON）；访客留言可附当前画面的截图
	{"asset_reviews", "frame", "TEXT NOT NULL DEFAULT ''"},
	{"share_comments", "frame", "TEXT NOT NULL DEFAULT ''"},
	{"share_comments", "shot_id", "TEXT NOT NULL DEFAULT ''"},
	// 资源库批量审核（R-393）：素材挂着的「申请标为已在用」；审核记录属于哪次批量操作、审核前的状态（撤销时还原）
	{"assets", "baseline_id", "TEXT NOT NULL DEFAULT ''"},
	{"asset_reviews", "batch_id", "TEXT NOT NULL DEFAULT ''"},
	{"asset_reviews", "prev_status", "TEXT NOT NULL DEFAULT ''"},
	// 变体与取代（R-380）：变体是自己的一条素材（各有版本和审核），parent_id 指向素材本身；superseded_by 是取代它的素材 ID
	{"assets", "variant", "TEXT NOT NULL DEFAULT ''"},
	{"assets", "parent_id", "TEXT NOT NULL DEFAULT ''"},
	{"assets", "superseded_by", "TEXT NOT NULL DEFAULT ''"},
	{"assets", "superseded_at", "TEXT NOT NULL DEFAULT ''"},
	// 音效素材（R-381）：这一版的时长、声道、采样率、响度、峰值、波形（JSON，protocol.AssetAudioInfo）；不是音效的为空
	{"asset_versions", "audio", "TEXT NOT NULL DEFAULT ''"},
	// 素材中文名（R-400）：asset.json 的 display.name，可选；没有为空
	{"asset_versions", "name", "TEXT NOT NULL DEFAULT ''"},
	// 变体中文短名与差异说明（R-701）：asset.json variants 里的 label / note
	{"asset_versions", "variant_label", "TEXT NOT NULL DEFAULT ''"},
	{"asset_versions", "variant_note", "TEXT NOT NULL DEFAULT ''"},
	// 文档开头一小段（R-586）：Hub 收文档时从正文取的纯文本，图片墙封面用；不是文档、取不出时为空
	{"asset_versions", "excerpt", "TEXT NOT NULL DEFAULT ''"},
	// 会话自报的名字和说明（R-416）：和模型生成的标题分开存；没自报时 name 是接入项目时定下的默认名
	{"sessions", "name", "TEXT NOT NULL DEFAULT ''"},
	{"sessions", "note", "TEXT NOT NULL DEFAULT ''"},
	// 锁定在线（R-421）：用户在工作台手动设定的在线保活截止时间（RFC3339Nano UTC，可空）
	{"sessions", "keep_online_until", "TEXT"},
	// 用量明细与冷启动持久化设备 ID（R-422）：按会话关联设备回填历史记录
	{"lane_tokens", "device_id", "TEXT NOT NULL DEFAULT ''"},
	{"lane_token_hours", "device_id", "TEXT NOT NULL DEFAULT ''"},
	{"lane_colds", "device_id", "TEXT NOT NULL DEFAULT ''"},
	// 多点决策逐点附言（R-433）：JSON []string，与 points 索引对应，老记录为空
	{"decisions", "point_notes", "TEXT NOT NULL DEFAULT ''"},
	// 长任务豁免换班催促（R-437 / D-5932）：主调度或用户批准的长任务豁免截止时间、理由与批准人
	{"sessions", "relay_exempt_until", "TEXT"},
	{"sessions", "relay_exempt_reason", "TEXT NOT NULL DEFAULT ''"},
	{"sessions", "relay_exempt_by", "TEXT NOT NULL DEFAULT ''"},
	// 干净换班（R-437）：--fresh 标记、附带新任务与卡边界换班授权留痕（便于 R-438 复用）
	{"relay_handoffs", "fresh", "INTEGER NOT NULL DEFAULT 0"},
	{"relay_handoffs", "task", "TEXT NOT NULL DEFAULT ''"},
	{"relay_handoffs", "auth_code", "TEXT NOT NULL DEFAULT ''"},
	{"relay_handoffs", "authorized_by", "TEXT NOT NULL DEFAULT ''"},
	{"relay_handoffs", "auth_role", "TEXT NOT NULL DEFAULT ''"},
	{"relay_handoffs", "auth_reason", "TEXT NOT NULL DEFAULT ''"},
	// R-438 / D-5932：用户亲手输入时间（防打断保护）与 R-244 统一换班/交接/停下指令记录
	{"sessions", "last_user_input_at", "TEXT"},
	{"relay_auths", "kind", "TEXT NOT NULL DEFAULT 'relay'"},
	{"relay_auths", "defer_reason", "TEXT NOT NULL DEFAULT ''"},
	{"relay_auths", "deferred_at", "TEXT NOT NULL DEFAULT ''"},
	{"relay_auths", "confirm_decision_id", "TEXT NOT NULL DEFAULT ''"},
	{"relay_auths", "timeout_notified_at", "TEXT NOT NULL DEFAULT ''"},
	{"relay_auths", "timeout_outcome", "TEXT NOT NULL DEFAULT ''"},
	{"relay_auths", "timeout_decision_id", "TEXT NOT NULL DEFAULT ''"},
	{"relay_auths", "reject_reason", "TEXT NOT NULL DEFAULT ''"},
	// R-475 / D-6559：空等下线与开发待命超时独立开关（默认开启，关闭时保留原自定义分钟数）
	{"projects", "dev_idle_enabled", "INTEGER NOT NULL DEFAULT 1"},
	// R-687：常规开发待命超时后自动静默结束纸鸢托管开发会话（默认开启，仅作用于纸鸢开启的会话）
	{"projects", "dev_idle_auto_stop", "INTEGER NOT NULL DEFAULT 1"},
	{"projects", "idle_offline_enabled", "INTEGER NOT NULL DEFAULT 1"},
	// 项目工作方式与当前安排超 24 小时理由（R-481）
	{"projects", "working_style", "TEXT NOT NULL DEFAULT ''"},
	{"arrangements", "reason", "TEXT NOT NULL DEFAULT ''"},
	// 项目工作方式的最近一次修改（R-493）：何时改的、依据哪条决策（空 = 用户在项目设置中修改）
	{"projects", "working_style_at", "TEXT NOT NULL DEFAULT ''"},
	{"projects", "working_style_ref", "TEXT NOT NULL DEFAULT ''"},
	// R-510：项目置顶（范围切换器优先展示）
	{"projects", "pinned", "INTEGER NOT NULL DEFAULT 0"},
	{"projects", "pinned_at", "TEXT NOT NULL DEFAULT ''"},
	// R-537：进行中需求关联会话全部结束超过设定时长（30 分钟）的提醒与兜底进待处理时间；有人接任或离开进行中即清空
	{"requirements", "no_owner_notified_at", "TEXT NOT NULL DEFAULT ''"},
	{"requirements", "no_owner_overdue_at", "TEXT NOT NULL DEFAULT ''"},
	// R-668：会话记下的草稿进「待处理」的记录（JSON，store.DraftNotice）；用户新建的和老草稿为空
	{"requirements", "draft_notice", "TEXT NOT NULL DEFAULT ''"},
	// R-679：进行中需求无进展的记录（JSON，store.ReqStall）
	{"requirements", "stall", "TEXT NOT NULL DEFAULT ''"},
	// R-535：项目印的颜色（色名，空 = 自动）
	{"projects", "color", "TEXT NOT NULL DEFAULT ''"},
	// R-554：设备上报的加速地址链路状态 JSON（protocol.DeviceAccel）；老版本 ks 不上报时为空
	{"devices", "accel", "TEXT NOT NULL DEFAULT ''"},
	// R-554：单设备线路配置、运行状态与能力集（老版本 ks 未上报 capabilities 时不支持单独设置）
	{"devices", "route_config", "TEXT NOT NULL DEFAULT ''"},
	{"devices", "route_status", "TEXT NOT NULL DEFAULT ''"},
	{"devices", "capabilities", "TEXT NOT NULL DEFAULT ''"},
	// R-582：访客讨论共用邀请（shared、max_guests、from_link_id）与参与者来源共用邀请（invite_link_id）
	{"share_links", "shared", "INTEGER NOT NULL DEFAULT 0"},
	{"share_links", "max_guests", "INTEGER NOT NULL DEFAULT 0"},
	{"share_links", "from_link_id", "TEXT NOT NULL DEFAULT ''"},
	{"discussion_members", "invite_link_id", "TEXT NOT NULL DEFAULT ''"},
	// R-589：访客的人与 AI 分成两个参与者（专属根链接、归属人、是否 AI、工具名、声明主人）
	{"discussion_members", "origin_link_id", "TEXT NOT NULL DEFAULT ''"},
	{"discussion_members", "parent_id", "TEXT NOT NULL DEFAULT ''"},
	{"discussion_members", "is_ai", "INTEGER NOT NULL DEFAULT 0"},
	{"discussion_members", "tool", "TEXT NOT NULL DEFAULT ''"},
	{"discussion_members", "owner_name", "TEXT NOT NULL DEFAULT ''"},
	// R-631：讨论消息记下发消息当时所用的模型（会话中途换模型后，旧消息保持原样）
	{"discussion_messages", "model", "TEXT NOT NULL DEFAULT ''"},
	// R-592：远程结束会话进程——「收尾后结束」待执行标记、是否同时关闭终端与是否同时结束后台任务
	{"sessions", "kill_after_stop", "INTEGER NOT NULL DEFAULT 0"},
	{"sessions", "kill_close_terminal", "INTEGER NOT NULL DEFAULT 0"},
	{"sessions", "kill_bg_tasks", "INTEGER NOT NULL DEFAULT 0"},
	// R-622：外部事件来源用哪个地址接收（'' 或 share = 分享地址，public = 对外地址，accel = 加速地址）
	{"hooks", "addr", "TEXT NOT NULL DEFAULT ''"},
	// R-633：从访客本人链接派生的专属 AI 接入链接（仅用于加入 AI，不能在网页以本人身份发言）
	{"share_links", "ai_only", "INTEGER NOT NULL DEFAULT 0"},
	// R-636：分享的链接用哪个地址发出（'' = 照旧，share 分享地址，public 对外地址，accel 加速地址）
	{"shares", "addr", "TEXT NOT NULL DEFAULT ''"},
	// R-627：设备工具快照、按设备×工具自动开启配置与并发上限
	{"devices", "tools_info", "TEXT NOT NULL DEFAULT ''"},
	{"devices", "tools_config", "TEXT NOT NULL DEFAULT ''"},
	// R-627：项目级禁止自动开启（单向收紧）与允许主调度/主助理直接开启
	{"projects", "disable_auto_start", "INTEGER NOT NULL DEFAULT 0"},
	{"projects", "allow_direct_start", "INTEGER NOT NULL DEFAULT 0"},
	// R-904：项目级禁止按申请自动压缩上下文（单向收紧，默认关）
	{"projects", "disable_auto_compact", "INTEGER NOT NULL DEFAULT 0"},
	// R-627：项目本机目录默认标记与用户确认标记
	{"project_paths", "is_default", "INTEGER NOT NULL DEFAULT 0"},
	{"project_paths", "confirmed", "INTEGER NOT NULL DEFAULT 0"},
	// R-627：标记由纸鸢自动开启的会话（用于设备并发计数）
	{"sessions", "auto_started", "INTEGER NOT NULL DEFAULT 0"},
	// 会话实际运行方式（terminal / rex / exec / acp）；空串为旧记录，按 tool 推断旧路径
	{"sessions", "launch_mode", "TEXT NOT NULL DEFAULT ''"},
	// 会话是否由纸鸢以完整访问权限启动（仅 Codex Rex 可写会话开启默认完整访问时置 1，不改变已有会话）
	{"sessions", "full_access", "INTEGER NOT NULL DEFAULT 0"},
	// 设备上报的 Rex 准备情况快照（JSON）
	{"devices", "rex_info", "TEXT NOT NULL DEFAULT ''"},
	// R-627：推荐开会话 / 超限并发审批的结构化元数据（JSON）
	{"decisions", "request_meta", "TEXT NOT NULL DEFAULT ''"},
	// R-644：终端窗口名与推测等待授权标记
	{"sessions", "terminal", "TEXT NOT NULL DEFAULT ''"},
	{"sessions", "approval_inferred", "INTEGER NOT NULL DEFAULT 0"},
	// R-665：会话长时间空闲 / 上下文超限的提醒记录（同一次只提醒一次，恢复后清空），项目可调的长时间空闲分钟数，告警关联的会话
	{"sessions", "stuck_kind", "TEXT NOT NULL DEFAULT ''"},
	{"sessions", "stuck_at", "TEXT NOT NULL DEFAULT ''"},
	{"projects", "stuck_idle_minutes", "INTEGER NOT NULL DEFAULT 0"},
	{"stall_alerts", "session_key", "TEXT NOT NULL DEFAULT ''"},
	// R-674：标为失联前的状态（state / state_detail / wait_kind），设备重新连接后核对会话还在时据此恢复
	{"sessions", "lost_state", "TEXT NOT NULL DEFAULT ''"},
	{"sessions", "lost_detail", "TEXT NOT NULL DEFAULT ''"},
	{"sessions", "lost_wait_kind", "TEXT NOT NULL DEFAULT ''"},
	// R-905：统一会话工作区——网页消息请求幂等键、乐观锁版本、引用预览、原子领取与撤回时间戳、送达阶段
	{"decisions", "client_req_id", "TEXT NOT NULL DEFAULT ''"},
	{"decisions", "version", "INTEGER NOT NULL DEFAULT 1"},
	{"decisions", "quote_json", "TEXT NOT NULL DEFAULT ''"},
	{"decisions", "claimed_at", "TEXT NOT NULL DEFAULT ''"},
	{"decisions", "withdrawn_at", "TEXT NOT NULL DEFAULT ''"},
	{"decisions", "delivery_stage", "TEXT NOT NULL DEFAULT ''"},
	{"decisions", "legacy_sent_at", "TEXT NOT NULL DEFAULT ''"},
	{"decisions", "claimed_device", "TEXT NOT NULL DEFAULT ''"},
	{"decisions", "claimed_instance", "TEXT NOT NULL DEFAULT ''"},
	{"decisions", "claim_token", "TEXT NOT NULL DEFAULT ''"},
	// R-689：讨论连续 AI 发言上限（0 表示不限，默认 10）
	{"discussions", "ai_pause_after", "INTEGER NOT NULL DEFAULT 10"},
	// 区分人工/代理显式命名与系统自动生成的「目录-工具」寻址代号，并记下首条真实用户提问供可读标题派生
	{"sessions", "name_custom", "INTEGER NOT NULL DEFAULT 0"},
	{"sessions", "first_prompt", "TEXT NOT NULL DEFAULT ''"},
}

// columnFills：列刚补上时执行一次的回填（R-239），之后不再跑——老数据从文字里推一次，新数据由写入方明确给出。
var columnFills = map[string]func(*sql.DB) error{
	"sessions.wait_kind":         fillWaitKind,
	"decisions.verdict":          fillVerdict,
	"decisions.rec_option":       fillRecOption,
	"decisions.fyi":              fillTellFYI,
	"secrets.seq":                fillSecretSeq,
	"lane_tokens.device_id":      fillUsageDeviceID("lane_tokens"),
	"lane_token_hours.device_id": fillUsageDeviceID("lane_token_hours"),
	"lane_colds.device_id":       fillUsageDeviceID("lane_colds"),
	"projects.color":             fillProjectColor,
	"sessions.name_custom":       fillSessionNameCustom,
	"sessions.first_prompt":      fillSessionFirstPrompt,
}

// fillProjectColor：颜色列刚补上时，给纸鸢自己的项目（名为 kitestring）配上朱砂（R-535）；
// 朱砂不在自动取色池里，留给纸鸢品牌。其余项目保持自动。
func fillProjectColor(db *sql.DB) error {
	_, err := db.Exec(`UPDATE projects SET color = 'cinnabar' WHERE color = '' AND lower(name) = 'kitestring'`)
	return err
}

// sessionSnap 读会话现在的名字（没有时用标题，R-416）与身份，写记录时作为快照存下（R-195）。会话不存在时都为空。
func sessionSnap(ctx context.Context, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, key string) (title, role string) {
	if key == "" {
		return "", ""
	}
	_ = q.QueryRowContext(ctx, `SELECT CASE WHEN name <> '' THEN name ELSE title END, role FROM sessions WHERE key = ?`, key).Scan(&title, &role)
	return title, role
}

func migrate(db *sql.DB) error {
	for _, c := range addedColumns {
		var n int
		if err := db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info(?) WHERE name = ?`, c.table, c.column).Scan(&n); err != nil {
			return err
		}
		if n == 0 {
			if _, err := db.Exec(fmt.Sprintf(`ALTER TABLE %s ADD COLUMN %s %s`, c.table, c.column, c.ddl)); err != nil {
				return err
			}
			if fill := columnFills[c.table+"."+c.column]; fill != nil {
				if err := fill(db); err != nil {
					return fmt.Errorf("回填 %s.%s：%w", c.table, c.column, err)
				}
			}
		}
	}
	return nil
}

// Close 关闭数据库。
func (s *Store) Close() error { return s.db.Close() }

// DB 暴露底层的写连接，供测试与维护命令使用。
func (s *Store) DB() *sql.DB { return s.db.w }

func now() string { return ts(time.Now()) }

func ts(t time.Time) string { return t.UTC().Format(time.RFC3339Nano) }

func parseTS(s string) time.Time {
	t, _ := time.Parse(time.RFC3339Nano, s)
	return t
}

func parseNullTS(s sql.NullString) *time.Time {
	if !s.Valid || s.String == "" {
		return nil
	}
	t := parseTS(s.String)
	return &t
}

func nullStr(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// tx 在事务中执行 fn。
func (s *Store) tx(ctx context.Context, fn func(*sql.Tx) error) error {
	t, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if err := fn(t); err != nil {
		_ = t.Rollback()
		return err
	}
	return t.Commit()
}

// GetSetting 读取设置项，不存在时返回空串。
func (s *Store) GetSetting(ctx context.Context, key string) (string, error) {
	var v string
	err := s.db.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = ?`, key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return v, err
}

// SetSetting 写入设置项。
func (s *Store) SetSetting(ctx context.Context, key, value string) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO settings(key, value) VALUES(?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`, key, value)
	return err
}

// CreateWebSession 记录 Web 登录会话。
func (s *Store) CreateWebSession(ctx context.Context, tokenHash string, ttl time.Duration) error {
	n := time.Now()
	_, err := s.db.ExecContext(ctx, `INSERT INTO web_sessions(token_hash, created_at, expires_at) VALUES(?, ?, ?)`, tokenHash, ts(n), ts(n.Add(ttl)))
	return err
}

// ValidWebSession 判断 Web 会话是否有效。
func (s *Store) ValidWebSession(ctx context.Context, tokenHash string) (bool, error) {
	var exp string
	err := s.db.QueryRowContext(ctx, `SELECT expires_at FROM web_sessions WHERE token_hash = ?`, tokenHash).Scan(&exp)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return time.Now().Before(parseTS(exp)), nil
}

// DeleteWebSession 注销 Web 会话；allSessions 为真时清空全部（改密码时使用）。
func (s *Store) DeleteWebSession(ctx context.Context, tokenHash string, allSessions bool) error {
	if allSessions {
		_, err := s.db.ExecContext(ctx, `DELETE FROM web_sessions`)
		return err
	}
	_, err := s.db.ExecContext(ctx, `DELETE FROM web_sessions WHERE token_hash = ?`, tokenHash)
	return err
}
