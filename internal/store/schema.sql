-- Kitestring Hub 数据库结构（版本 1）。
-- 时间统一存 RFC3339Nano UTC 文本；JSON 字段存文本。

CREATE TABLE IF NOT EXISTS settings (
	key   TEXT PRIMARY KEY,
	value TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS web_sessions (
	token_hash TEXT PRIMARY KEY,
	created_at TEXT NOT NULL,
	expires_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS workspaces (
	id         TEXT PRIMARY KEY,
	name       TEXT NOT NULL,
	notify     TEXT NOT NULL DEFAULT '{}', -- 通知渠道配置 JSON
	created_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS devices (
	id          TEXT PRIMARY KEY,
	name        TEXT NOT NULL UNIQUE,
	token_hash  TEXT NOT NULL UNIQUE,
	hostname    TEXT NOT NULL DEFAULT '',
	platform    TEXT NOT NULL DEFAULT '',
	version     TEXT NOT NULL DEFAULT '',
	revoked     INTEGER NOT NULL DEFAULT 0,
	online      INTEGER NOT NULL DEFAULT 0,
	last_seen   TEXT,
	created_at  TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS projects (
	id           TEXT PRIMARY KEY,
	name         TEXT NOT NULL,
	remote       TEXT NOT NULL DEFAULT '', -- 归一化后的 git remote，空表示按设备+路径
	workspace_id TEXT REFERENCES workspaces(id) ON DELETE SET NULL,
	doc_root     TEXT NOT NULL DEFAULT '',
	pinned       INTEGER NOT NULL DEFAULT 0,
	pinned_at    TEXT NOT NULL DEFAULT '',
	created_at   TEXT NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS projects_remote ON projects(remote) WHERE remote <> '';

-- 合并项目后保留的源项目 git remote 别名（R-685）：旧目录上报或新目录 / 新 worktree 使用旧 remote 时直接解析到目标项目。
CREATE TABLE IF NOT EXISTS project_remotes (
	remote     TEXT PRIMARY KEY,
	project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
	created_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS project_remotes_project ON project_remotes(project_id);

-- 工作空间（R-510）：用于组合多个需要协同开发的项目，与旧的 workspaces（通知分组）无关；一个项目可属于多个工作空间。
CREATE TABLE IF NOT EXISTS spaces (
	id          TEXT PRIMARY KEY,
	name        TEXT NOT NULL,
	description TEXT NOT NULL DEFAULT '',
	created_at  TEXT NOT NULL,
	updated_at  TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS space_projects (
	space_id   TEXT NOT NULL REFERENCES spaces(id) ON DELETE CASCADE,
	project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
	sort_order INTEGER NOT NULL DEFAULT 0,
	added_at   TEXT NOT NULL,
	PRIMARY KEY (space_id, project_id)
);
CREATE INDEX IF NOT EXISTS space_projects_project ON space_projects(project_id);

CREATE TABLE IF NOT EXISTS project_paths (
	device_id  TEXT NOT NULL REFERENCES devices(id) ON DELETE CASCADE,
	path       TEXT NOT NULL,
	project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
	PRIMARY KEY (device_id, path)
);

CREATE TABLE IF NOT EXISTS sessions (
	key            TEXT PRIMARY KEY, -- tool:session_id
	tool           TEXT NOT NULL,
	session_id     TEXT NOT NULL,
	device_id      TEXT NOT NULL REFERENCES devices(id) ON DELETE CASCADE,
	project_id     TEXT REFERENCES projects(id) ON DELETE SET NULL,
	client         TEXT NOT NULL DEFAULT '',
	model          TEXT NOT NULL DEFAULT '',
	cwd            TEXT NOT NULL DEFAULT '',
	branch         TEXT NOT NULL DEFAULT '',
	dirty          INTEGER NOT NULL DEFAULT 0,
	state          TEXT NOT NULL,
	state_detail   TEXT NOT NULL DEFAULT '',
	last_prompt    TEXT NOT NULL DEFAULT '',
	summary        TEXT NOT NULL DEFAULT '',
	state_since    TEXT NOT NULL DEFAULT '',
	turns          INTEGER NOT NULL DEFAULT 0,
	turn_tools     INTEGER NOT NULL DEFAULT 0,
	last_tool      TEXT NOT NULL DEFAULT '',
	last_tool_at   TEXT NOT NULL DEFAULT '',
	subagents      INTEGER NOT NULL DEFAULT 0,
	perm_mode      TEXT NOT NULL DEFAULT '',
	compactions    INTEGER NOT NULL DEFAULT 0,
	worktree       INTEGER NOT NULL DEFAULT 0,
	title          TEXT NOT NULL DEFAULT '',
	phase          TEXT NOT NULL DEFAULT '', -- 已停用（R-125）：不再让模型猜阶段
	digest_done    TEXT NOT NULL DEFAULT '',
	digest_ask     TEXT NOT NULL DEFAULT '',
	started_at          TEXT NOT NULL,
	last_active_at      TEXT NOT NULL,
	ended_at            TEXT,
	keep_online_until   TEXT,
	relay_exempt_until  TEXT,
	relay_exempt_reason TEXT NOT NULL DEFAULT '',
	relay_exempt_by     TEXT NOT NULL DEFAULT '',
	last_user_input_at  TEXT
);
CREATE INDEX IF NOT EXISTS sessions_device ON sessions(device_id);

CREATE TABLE IF NOT EXISTS events (
	id          TEXT PRIMARY KEY, -- ULID，幂等
	device_id   TEXT NOT NULL,
	session_key TEXT NOT NULL,
	name        TEXT NOT NULL,
	time        TEXT NOT NULL,
	payload     TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS events_session ON events(session_key, time);
CREATE INDEX IF NOT EXISTS events_time ON events(time);

CREATE TABLE IF NOT EXISTS requirements (
	id          TEXT PRIMARY KEY,
	seq         INTEGER NOT NULL UNIQUE, -- 人类可读编号 R-<seq>
	project_id  TEXT REFERENCES projects(id) ON DELETE SET NULL,
	title       TEXT NOT NULL,
	detail      TEXT NOT NULL DEFAULT '',
	status      TEXT NOT NULL,
	priority    TEXT NOT NULL DEFAULT 'P2',
	source      TEXT NOT NULL DEFAULT '',
	acceptance  TEXT NOT NULL DEFAULT '',
	doc_link    TEXT NOT NULL DEFAULT '',
	created_by  TEXT NOT NULL DEFAULT '',
	created_at  TEXT NOT NULL,
	updated_at  TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS requirement_sessions (
	requirement_id TEXT NOT NULL REFERENCES requirements(id) ON DELETE CASCADE,
	session_key    TEXT NOT NULL REFERENCES sessions(key) ON DELETE CASCADE,
	linked_at      TEXT NOT NULL,
	PRIMARY KEY (requirement_id, session_key)
);

CREATE TABLE IF NOT EXISTS decisions (
	id             TEXT PRIMARY KEY,
	seq            INTEGER NOT NULL UNIQUE, -- D-<seq>
	session_key    TEXT, -- 目标会话（D15），可被用户转交
	origin_session TEXT,
	project_id     TEXT REFERENCES projects(id) ON DELETE SET NULL,
	requirement_id TEXT REFERENCES requirements(id) ON DELETE SET NULL,
	question       TEXT NOT NULL,
	context        TEXT NOT NULL DEFAULT '',
	options        TEXT NOT NULL DEFAULT '[]',
	recommendation TEXT NOT NULL DEFAULT '',
	short_title    TEXT NOT NULL DEFAULT '',
	status         TEXT NOT NULL, -- pending | answered | delivered | closed
	answer         TEXT NOT NULL DEFAULT '',
	created_at     TEXT NOT NULL,
	answered_at    TEXT,
	delivered_at   TEXT,
	delivered_turn TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS decisions_status ON decisions(status);
-- 最近动态（R-296）按时间倒序取最近 n 条
CREATE INDEX IF NOT EXISTS decisions_created ON decisions(created_at);
CREATE INDEX IF NOT EXISTS decisions_answered ON decisions(answered_at);

CREATE TABLE IF NOT EXISTS files (
	id         TEXT PRIMARY KEY,
	name       TEXT NOT NULL,
	mime       TEXT NOT NULL,
	size       INTEGER NOT NULL,
	sha256     TEXT NOT NULL,
	uploader   TEXT NOT NULL, -- user | device:<id>
	created_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS evidence (
	id             TEXT PRIMARY KEY,
	requirement_id TEXT NOT NULL REFERENCES requirements(id) ON DELETE CASCADE,
	session_key    TEXT,
	kind           TEXT NOT NULL,
	summary        TEXT NOT NULL,
	link           TEXT NOT NULL DEFAULT '',
	voided         INTEGER NOT NULL DEFAULT 0,
	created_at     TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS evidence_created ON evidence(created_at); -- 最近动态（R-296）

-- 计划（R-43）：需求之上的一层，按顺序分阶段推进、逐阶段验收。
CREATE TABLE IF NOT EXISTS plans (
	id            TEXT PRIMARY KEY,
	seq           INTEGER NOT NULL UNIQUE, -- P-<seq>
	project_id    TEXT REFERENCES projects(id) ON DELETE SET NULL,
	title         TEXT NOT NULL,
	goal          TEXT NOT NULL DEFAULT '',
	owner_session TEXT NOT NULL DEFAULT '', -- 负责会话：阶段解锁后需求自动交给它
	status        TEXT NOT NULL, -- draft | active | done | shelved
	created_by    TEXT NOT NULL DEFAULT '',
	created_at    TEXT NOT NULL,
	updated_at    TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS plan_stages (
	id         TEXT PRIMARY KEY,
	plan_id    TEXT NOT NULL REFERENCES plans(id) ON DELETE CASCADE,
	seq        INTEGER NOT NULL, -- 阶段顺序，从 1 开始
	title      TEXT NOT NULL,
	status     TEXT NOT NULL, -- locked | active | review | passed
	summary    TEXT NOT NULL DEFAULT '', -- Agent 交的阶段小结
	summary_at TEXT NOT NULL DEFAULT '',
	passed_at  TEXT NOT NULL DEFAULT ''
);

-- 浏览器系统推送订阅（R-49 Web Push）：一台设备上的一个浏览器 / 主屏 App 一条
CREATE TABLE IF NOT EXISTS push_subs (
	id         TEXT PRIMARY KEY,
	endpoint   TEXT NOT NULL UNIQUE,
	p256dh     TEXT NOT NULL,
	auth       TEXT NOT NULL,
	name       TEXT NOT NULL DEFAULT '', -- 设备说明，如“iPhone · 主屏 App”
	origin     TEXT NOT NULL DEFAULT '', -- 订阅时的网页来源，作为 VAPID 联系方式
	created_at TEXT NOT NULL,
	last_ok_at TEXT NOT NULL DEFAULT ''
);

-- passkey（R-7）：只存公钥与计数器等验证所需的数据（webauthn.Credential 的 JSON），不存任何秘密
CREATE TABLE IF NOT EXISTS passkeys (
	id           TEXT PRIMARY KEY, -- 凭据 ID（base64url）
	name         TEXT NOT NULL DEFAULT '',
	origin       TEXT NOT NULL,     -- 注册时的网页来源，登录只接受这些来源
	rp_id        TEXT NOT NULL,
	credential   TEXT NOT NULL,
	created_at   TEXT NOT NULL,
	last_used_at TEXT NOT NULL DEFAULT ''
);

-- 参谋授权窗口（R-163）：你在网页上授权一个 Adv 会话在到期前代你答复决策（风险档不超过 max_risk）；
-- 开启、撤销都记在这里，到期按 expires_at 判断，不删除，作为留痕
CREATE TABLE IF NOT EXISTS grants (
	id          TEXT PRIMARY KEY,
	seq         INTEGER NOT NULL UNIQUE, -- G-<seq>
	project_id  TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
	session_key TEXT NOT NULL,
	max_risk    TEXT NOT NULL, -- low | medium
	expires_at  TEXT NOT NULL,
	created_at  TEXT NOT NULL,
	revoked_at  TEXT NOT NULL DEFAULT ''
);

-- 离开期间小结（R-165）：Adv 写给你的总述（每个项目一份，覆盖写入）与逐条验收建议（每条需求一份，覆盖写入）。
-- 其余内容（代答、放行、待验收、未答决策、受阻、团队消息）由 hub 从已有记录自动汇总，不另存
CREATE TABLE IF NOT EXISTS morning_notes (
	project_id TEXT PRIMARY KEY REFERENCES projects(id) ON DELETE CASCADE,
	text       TEXT NOT NULL,
	by_session TEXT NOT NULL,
	at         TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS review_advice (
	requirement_id TEXT PRIMARY KEY REFERENCES requirements(id) ON DELETE CASCADE,
	verdict        TEXT NOT NULL, -- pass | return
	reason         TEXT NOT NULL,
	by_session     TEXT NOT NULL,
	at             TEXT NOT NULL
);

-- 需求状态变更历史（R-153）：每次换状态一行。actor：user 你 / agent 会话 / system 系统；via 是经由（网页、Agent 工具、放行……）；
-- ref 是关联记录的编号（放行、退回修改等，D-x）。只从上线起记录
CREATE TABLE IF NOT EXISTS status_changes (
	id             TEXT PRIMARY KEY,
	requirement_id TEXT NOT NULL REFERENCES requirements(id) ON DELETE CASCADE,
	from_status    TEXT NOT NULL,
	to_status      TEXT NOT NULL,
	actor          TEXT NOT NULL,
	session_key    TEXT NOT NULL DEFAULT '',
	role           TEXT NOT NULL DEFAULT '',
	via            TEXT NOT NULL DEFAULT '',
	ref            TEXT NOT NULL DEFAULT '',
	at             TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS status_changes_req ON status_changes(requirement_id, at);
CREATE INDEX IF NOT EXISTS status_changes_at ON status_changes(at);

-- Hub 自己的模型调用计量（R-120）：每次接口调用一行——功能、模型、成败、接口返回的 token 用量（has_usage = 0 表示接口没返回）、耗时。
-- 只记计量，不存提示词或输出，也不读用户对话内容。只从上线起记录，保留 35 天。
CREATE TABLE IF NOT EXISTS ai_calls (
	id          TEXT PRIMARY KEY,
	feature     TEXT NOT NULL,
	model       TEXT NOT NULL DEFAULT '',
	ok          INTEGER NOT NULL,
	prompt_tok  INTEGER NOT NULL DEFAULT 0,
	compl_tok   INTEGER NOT NULL DEFAULT 0,
	has_usage   INTEGER NOT NULL DEFAULT 0,
	duration_ms INTEGER NOT NULL DEFAULT 0,
	at          TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS ai_calls_at ON ai_calls(at);

-- 停止后台进程的留痕（R-209）：谁、什么时候、哪台设备、哪个进程、结果。进程以“进程号@启动时间”认（proc_id）；
-- signal：SIGTERM / SIGKILL，没发信号时为空；result：exited / running / killed / failed / refused / gone
CREATE TABLE IF NOT EXISTS proc_stops (
	id          TEXT PRIMARY KEY,
	device_id   TEXT NOT NULL,
	device_name TEXT NOT NULL DEFAULT '',
	proc_id     TEXT NOT NULL,
	pid         INTEGER NOT NULL,
	cmd         TEXT NOT NULL DEFAULT '',
	project     TEXT NOT NULL DEFAULT '',
	session_key TEXT NOT NULL DEFAULT '',
	state       TEXT NOT NULL DEFAULT '',
	by          TEXT NOT NULL DEFAULT '',
	signal      TEXT NOT NULL DEFAULT '',
	result      TEXT NOT NULL,
	detail      TEXT NOT NULL DEFAULT '',
	at          TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS proc_stops_at ON proc_stops(at);

-- 忽略孤儿进程（R-209）：只对孤儿；按设备 + “进程号@启动时间”认，进程号被复用后的新进程不受影响。
-- 行本身就是留痕：谁、何时忽略（by / at），谁、何时取消（undone_by / undone_at）；进程退出后 ended_at 记下失效时间
CREATE TABLE IF NOT EXISTS proc_ignores (
	id          TEXT PRIMARY KEY,
	device_id   TEXT NOT NULL,
	device_name TEXT NOT NULL DEFAULT '',
	proc_id     TEXT NOT NULL,
	pid         INTEGER NOT NULL,
	cmd         TEXT NOT NULL DEFAULT '',
	project     TEXT NOT NULL DEFAULT '',
	session_key TEXT NOT NULL DEFAULT '',
	by          TEXT NOT NULL DEFAULT '',
	at          TEXT NOT NULL,
	undone_by   TEXT NOT NULL DEFAULT '',
	undone_at   TEXT,
	ended_at    TEXT
);
CREATE INDEX IF NOT EXISTS proc_ignores_live ON proc_ignores(device_id, proc_id) WHERE undone_at IS NULL AND ended_at IS NULL;

-- 提交（R-156）：daemon 读本地 git log 上报的、标题写了需求编号或是 revert 的提交，以及 Agent 手动关联 / 上报 CI 的提交。
-- 纸鸢只记录与展示，不改仓库、不触发 CI。reqs 是关联的需求编号，写成 ",R-12,R-13,"；reverts 是它回滚的提交哈希；
-- source：git 本地采集 / agent 手动。ci_*：CI 结果（只读，来自 Agent 上报或 GitHub 只读接口），ci_at 是最后一次查询或上报的时间
CREATE TABLE IF NOT EXISTS commits (
	project_id   TEXT NOT NULL,
	sha          TEXT NOT NULL,
	subject      TEXT NOT NULL DEFAULT '',
	committed_at TEXT NOT NULL DEFAULT '',
	reverts      TEXT NOT NULL DEFAULT '',
	reqs         TEXT NOT NULL DEFAULT '',
	source       TEXT NOT NULL DEFAULT 'git',
	session_key  TEXT NOT NULL DEFAULT '',
	ci_state     TEXT NOT NULL DEFAULT '',
	ci_url       TEXT NOT NULL DEFAULT '',
	ci_source    TEXT NOT NULL DEFAULT '',
	ci_at        TEXT NOT NULL DEFAULT '',
	created_at   TEXT NOT NULL,
	PRIMARY KEY (project_id, sha)
);

-- 工作台泳道时间线（R-205）：每个会话、每个子任务每分钟的工具调用次数（PreToolUse）。
-- agent_id 为空是主会话那条。新事件只把它所在那一分钟加一，算过的分钟不再重算（daemon 断线重放的迟到事件补进它真实的那一分钟）。
-- minute 是 Unix 分钟（秒 / 60）。保留 30 天；lane_hours 同时按小时累计（近 1 周档直接读它），30 天前的只剩小时级。
-- token 用量（R-206）按模型分行，放在旁表 lane_tokens / lane_token_hours。
CREATE TABLE IF NOT EXISTS lane_minutes (
	session_key TEXT NOT NULL,
	agent_id    TEXT NOT NULL DEFAULT '',
	minute      INTEGER NOT NULL,
	calls       INTEGER NOT NULL DEFAULT 0,
	PRIMARY KEY (session_key, agent_id, minute)
) WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS lane_minutes_minute ON lane_minutes(minute);
CREATE TABLE IF NOT EXISTS lane_hours (
	session_key TEXT NOT NULL,
	agent_id    TEXT NOT NULL DEFAULT '',
	minute      INTEGER NOT NULL, -- 整点的 Unix 分钟
	calls       INTEGER NOT NULL DEFAULT 0,
	PRIMARY KEY (session_key, agent_id, minute)
) WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS lane_hours_minute ON lane_hours(minute);

-- 时间线上的时段（R-205）：kind = tool 长命令（工具开始到结束超过 20 秒），wait 用 ks wait 待命。
-- ref 是 tool_use_id 或 KsWait 事件的 id；end_ms 为空表示还没结束（待命最长画到 until_ms）。时间都是 Unix 毫秒。保留 30 天。
CREATE TABLE IF NOT EXISTS lane_spans (
	session_key TEXT NOT NULL,
	agent_id    TEXT NOT NULL DEFAULT '',
	kind        TEXT NOT NULL,
	ref         TEXT NOT NULL,
	label       TEXT NOT NULL DEFAULT '',
	start_ms    INTEGER NOT NULL,
	end_ms      INTEGER,
	until_ms    INTEGER,
	PRIMARY KEY (session_key, kind, ref)
);
CREATE INDEX IF NOT EXISTS lane_spans_start ON lane_spans(start_ms);

-- 子任务（R-205）：每个子代理一行，结束后也留着（时间线上留到滑出窗口），保留 30 天。
CREATE TABLE IF NOT EXISTS lane_agents (
	session_key TEXT NOT NULL,
	agent_id    TEXT NOT NULL,
	label       TEXT NOT NULL DEFAULT '',
	agent_type  TEXT NOT NULL DEFAULT '',
	started_ms  INTEGER NOT NULL,
	ended_ms    INTEGER,
	PRIMARY KEY (session_key, agent_id)
);

-- 子任务派发信息（R-649）：daemon 从 Claude Code 子任务的 meta.json 与任务说明第一行读出。
-- pick：set 指定了模型 / inherit 没指定（跟主会话同一模型）/ 空 看不到；model 是指定的模型；tier / reason 是「模型：档位 — 理由」。
-- 读不到的字段留空，用量页显示「看不到」。updated_ms 用于和用量一起按保留期清理。
CREATE TABLE IF NOT EXISTS lane_agent_meta (
	session_key TEXT NOT NULL,
	agent_id    TEXT NOT NULL,
	label       TEXT NOT NULL DEFAULT '',
	agent_type  TEXT NOT NULL DEFAULT '',
	pick        TEXT NOT NULL DEFAULT '',
	model       TEXT NOT NULL DEFAULT '',
	tier        TEXT NOT NULL DEFAULT '',
	reason      TEXT NOT NULL DEFAULT '',
	updated_ms  INTEGER NOT NULL,
	PRIMARY KEY (session_key, agent_id)
) WITHOUT ROWID;

-- token 用量（R-206）：各设备 daemon 从对话记录读出、按分钟汇总上传的数字（不含对话内容），每个会话 / 子任务、每个模型、每分钟一行。
-- inp 没命中缓存的输入，cw 写缓存（cw1h 是其中 1 小时档的，其余 5 分钟档），cr 读缓存，out 输出，n 回复次数。新算 = inp + cw + out；命中率 = cr / (cr + inp + cw)。
-- daemon 发的是累计值（绝对值），这里直接覆盖，重发不重复计；lane_token_hours 由同一小时的分钟重新求和。保留与压缩和 lane_minutes 一样。
CREATE TABLE IF NOT EXISTS lane_tokens (
	session_key TEXT NOT NULL,
	agent_id    TEXT NOT NULL DEFAULT '',
	model       TEXT NOT NULL DEFAULT '',
	minute      INTEGER NOT NULL,
	device_id   TEXT NOT NULL DEFAULT '',
	inp         INTEGER NOT NULL DEFAULT 0,
	cw          INTEGER NOT NULL DEFAULT 0,
	cw1h        INTEGER NOT NULL DEFAULT 0,
	cr          INTEGER NOT NULL DEFAULT 0,
	out         INTEGER NOT NULL DEFAULT 0,
	n           INTEGER NOT NULL DEFAULT 0,
	PRIMARY KEY (session_key, agent_id, minute, model)
) WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS lane_tokens_minute ON lane_tokens(minute);
CREATE TABLE IF NOT EXISTS lane_token_hours (
	session_key TEXT NOT NULL,
	agent_id    TEXT NOT NULL DEFAULT '',
	model       TEXT NOT NULL DEFAULT '',
	minute      INTEGER NOT NULL, -- 整点的 Unix 分钟
	device_id   TEXT NOT NULL DEFAULT '',
	inp         INTEGER NOT NULL DEFAULT 0,
	cw          INTEGER NOT NULL DEFAULT 0,
	cw1h        INTEGER NOT NULL DEFAULT 0,
	cr          INTEGER NOT NULL DEFAULT 0,
	out         INTEGER NOT NULL DEFAULT 0,
	n           INTEGER NOT NULL DEFAULT 0,
	PRIMARY KEY (session_key, agent_id, minute, model)
) WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS lane_token_hours_minute ON lane_token_hours(minute);

-- 冷启动（R-206）：单次回复写缓存超过 1.5 万 token。cause：idle 闲置 / compact 上下文压缩 / model 换模型 / start 第一次回复 / other。保留 30 天。
CREATE TABLE IF NOT EXISTS lane_colds (
	session_key TEXT NOT NULL,
	agent_id    TEXT NOT NULL DEFAULT '',
	at_ms       INTEGER NOT NULL,
	device_id   TEXT NOT NULL DEFAULT '',
	model       TEXT NOT NULL DEFAULT '',
	tokens      INTEGER NOT NULL,
	cause       TEXT NOT NULL,
	idle_min    INTEGER NOT NULL DEFAULT 0,
	prev_model  TEXT NOT NULL DEFAULT '',
	PRIMARY KEY (session_key, agent_id, at_ms)
);
CREATE INDEX IF NOT EXISTS lane_colds_at ON lane_colds(at_ms);

-- 后台命令（R-208，shell 泳道）：各设备 daemon 记下的 run_in_background 命令（Codex 是会话下的后台 shell），每条一行，daemon 有变化时整条覆盖。
-- ref 是 tool_use_id（Codex 是“sh-进程号@启动时间”），tid 是对应 R-162 后台任务的 ID；kind：build 构建 / 测试、deploy 部署、service 服务、poll 轮询、other。
-- status：running / ok / failed / stopped / ended（已结束，退出码未知）/ lost（结束时间也不知道）。last_line 是最后一行输出的摘要（截断），不存输出内容。
-- hot：跑飞（cpu / mem），hot_ms 开始时刻，rss_kb 当时整棵进程树的内存。时间都是 Unix 毫秒。保留 30 天。
CREATE TABLE IF NOT EXISTS lane_shells (
	session_key TEXT NOT NULL,
	ref         TEXT NOT NULL,
	agent_id    TEXT NOT NULL DEFAULT '',
	tid         TEXT NOT NULL DEFAULT '',
	device_id   TEXT NOT NULL DEFAULT '',
	kind        TEXT NOT NULL DEFAULT 'other',
	label       TEXT NOT NULL DEFAULT '',
	cmd         TEXT NOT NULL DEFAULT '',
	start_ms    INTEGER NOT NULL,
	end_ms      INTEGER,
	status      TEXT NOT NULL,
	exit_code   INTEGER,
	last_line   TEXT NOT NULL DEFAULT '',
	hot         TEXT NOT NULL DEFAULT '',
	hot_ms      INTEGER,
	rss_kb      INTEGER NOT NULL DEFAULT 0,
	PRIMARY KEY (session_key, ref)
);
CREATE INDEX IF NOT EXISTS lane_shells_start ON lane_shells(start_ms);

-- 会话交接（R-224）：换会话 / 换工具 / 换设备时，旧会话用 handoff_write 写结构化交接，新会话 ks role 接任时自动注入。
-- status：requested 用户点了「交接」、等旧会话写；written 已写好、等新会话接任；taken 已被接任（taken_by / taken_at）。
CREATE TABLE IF NOT EXISTS handoffs (
	id           TEXT PRIMARY KEY,
	project_id   TEXT NOT NULL,
	role         TEXT NOT NULL,
	from_session TEXT NOT NULL,
	from_title   TEXT NOT NULL DEFAULT '',
	status       TEXT NOT NULL,
	doing        TEXT NOT NULL DEFAULT '',
	waiting      TEXT NOT NULL DEFAULT '',
	rules        TEXT NOT NULL DEFAULT '',
	next         TEXT NOT NULL DEFAULT '',
	notes        TEXT NOT NULL DEFAULT '',
	requested_at TEXT NOT NULL DEFAULT '',
	written_at   TEXT NOT NULL DEFAULT '',
	taken_by     TEXT NOT NULL DEFAULT '',
	taken_title  TEXT NOT NULL DEFAULT '',
	taken_at     TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS handoffs_project_role ON handoffs(project_id, role);
CREATE INDEX IF NOT EXISTS handoffs_from ON handoffs(from_session);

-- 定向交接单与自主换班接力（R-426）：支持轻接入（lite）与全身份按会话定向交班（H-<seq>）。
-- status：pending 待新会话接班；completed 已完成原子过户；expired 超时自动失效；canceled 已取消。
CREATE TABLE IF NOT EXISTS relay_handoffs (
	id                TEXT PRIMARY KEY,
	seq               INTEGER NOT NULL UNIQUE, -- H-<seq>
	project_id        TEXT NOT NULL DEFAULT '',
	from_session      TEXT NOT NULL,
	from_role         TEXT NOT NULL DEFAULT '',
	from_name         TEXT NOT NULL DEFAULT '',
	from_note         TEXT NOT NULL DEFAULT '',
	from_title        TEXT NOT NULL DEFAULT '',
	from_tool         TEXT NOT NULL DEFAULT '',
	from_model        TEXT NOT NULL DEFAULT '',
	cwd               TEXT NOT NULL DEFAULT '',
	requirements_json TEXT NOT NULL DEFAULT '[]',
	keep_online_until TEXT NOT NULL DEFAULT '',
	doing             TEXT NOT NULL DEFAULT '',
	agreements        TEXT NOT NULL DEFAULT '',
	caveats           TEXT NOT NULL DEFAULT '',
	context_tokens    INTEGER NOT NULL DEFAULT 0,
	context_max       INTEGER NOT NULL DEFAULT 0,
	relay_seq         INTEGER NOT NULL DEFAULT 1,
	chain_root        TEXT NOT NULL DEFAULT '',
	reason            TEXT NOT NULL DEFAULT '',
	spawn_mode        TEXT NOT NULL DEFAULT '', -- auto | manual
	to_session        TEXT NOT NULL DEFAULT '',
	to_title          TEXT NOT NULL DEFAULT '',
	to_tool           TEXT NOT NULL DEFAULT '',
	to_conv_id        TEXT NOT NULL DEFAULT '',
	status            TEXT NOT NULL DEFAULT 'pending',
	created_at        TEXT NOT NULL,
	expires_at        TEXT NOT NULL,
	completed_at      TEXT NOT NULL DEFAULT '',
	canceled_at       TEXT NOT NULL DEFAULT '',
	fresh             INTEGER NOT NULL DEFAULT 0,
	task              TEXT NOT NULL DEFAULT '',
	auth_code         TEXT NOT NULL DEFAULT '',
	authorized_by     TEXT NOT NULL DEFAULT '',
	auth_role         TEXT NOT NULL DEFAULT '',
	auth_reason       TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS relay_handoffs_from ON relay_handoffs(from_session, status);
CREATE INDEX IF NOT EXISTS relay_handoffs_to ON relay_handoffs(to_session);
CREATE INDEX IF NOT EXISTS relay_handoffs_project ON relay_handoffs(project_id, created_at);
CREATE INDEX IF NOT EXISTS relay_handoffs_chain ON relay_handoffs(chain_root, created_at);
CREATE INDEX IF NOT EXISTS relay_handoffs_status_exp ON relay_handoffs(status, expires_at);

-- 换班授权与指令记录（R-437 / R-438 与 R-244 统一模型）：由主调度（pm）或用户（user）发起，
-- 编号 RA-<seq>；覆盖换班指令（relay）、角色交接（handoff）与停下（stop）三类指令。
CREATE TABLE IF NOT EXISTS relay_auths (
	id                  TEXT PRIMARY KEY,
	seq                 INTEGER NOT NULL UNIQUE, -- RA-<seq>
	kind                TEXT NOT NULL DEFAULT 'relay', -- relay | handoff | stop
	project_id          TEXT NOT NULL DEFAULT '',
	target_session      TEXT NOT NULL,
	issuer_kind         TEXT NOT NULL, -- pm | user
	issuer_session      TEXT NOT NULL DEFAULT '',
	issuer_role         TEXT NOT NULL DEFAULT '',
	fresh               INTEGER NOT NULL DEFAULT 1,
	task                TEXT NOT NULL DEFAULT '',
	reason              TEXT NOT NULL DEFAULT '',
	decision_id         TEXT NOT NULL DEFAULT '',
	handoff_code        TEXT NOT NULL DEFAULT '',
	status              TEXT NOT NULL DEFAULT 'active', -- confirm_pending | active | deferred | used | expired | rejected | revoked
	defer_reason        TEXT NOT NULL DEFAULT '',
	deferred_at         TEXT NOT NULL DEFAULT '',
	confirm_decision_id TEXT NOT NULL DEFAULT '',
	timeout_notified_at TEXT NOT NULL DEFAULT '',
	timeout_outcome     TEXT NOT NULL DEFAULT '', -- pm_notified | user_inbox
	timeout_decision_id TEXT NOT NULL DEFAULT '',
	reject_reason       TEXT NOT NULL DEFAULT '',
	created_at          TEXT NOT NULL,
	expires_at          TEXT NOT NULL,
	used_at             TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS relay_auths_target ON relay_auths(target_session, status, expires_at);
CREATE INDEX IF NOT EXISTS relay_auths_project ON relay_auths(project_id, created_at);

-- 暂时离开（R-210）：你点「暂时离开」时记一行，起点就是这一刻；只能由你点「结束离开」结束（ended_at）。
-- expect_minutes 是预估离开多久（0 = 不确定），只用来标「已超过预估」；scope 是给主助理的授权范围（none 不代答 / low / medium），
-- 开离开时按它给各项目的主助理开授权窗口（grants.away_id 指回这里）；hold_push = 这次离开期间连推送类也先攒着（拿不准的仍推）。
-- calm_since：最近一次「能处理的都处理完」开始成立的时间；settled_at：最近一次生成阶段性报告的时间；
CREATE TABLE IF NOT EXISTS aways (
	id             TEXT PRIMARY KEY,
	seq            INTEGER NOT NULL UNIQUE, -- A-<seq>
	started_at     TEXT NOT NULL,
	expect_minutes INTEGER NOT NULL DEFAULT 0,
	scope          TEXT NOT NULL DEFAULT 'none',
	hold_push      INTEGER NOT NULL DEFAULT 0,
	ended_at       TEXT NOT NULL DEFAULT '',
	calm_since     TEXT NOT NULL DEFAULT '',
	settled_at     TEXT NOT NULL DEFAULT '',
	worked         INTEGER NOT NULL DEFAULT 0 -- 上次阶段性报告之后有没有发生过事（会话在跑、有推送 / 处理）
);

-- 离开期间发生的事（R-210），给时段报告用：
-- tier = push 推了 / hold 勿扰先攒着 / merge 合并进报告 / skip 不推（已可代答、会话空闲）/ user 你在某台设备上处理了 / settled 阶段性报告；
-- event 是通知事件或你的操作，ref 是关联编号（D-x / R-x / P-x），device 是你处理时用的设备（如 iPhone）；
-- normal = 不在离开时这条会不会推
CREATE TABLE IF NOT EXISTS away_events (
	id         TEXT PRIMARY KEY,
	away_id    TEXT NOT NULL REFERENCES aways(id) ON DELETE CASCADE,
	at         TEXT NOT NULL,
	tier       TEXT NOT NULL,
	event      TEXT NOT NULL DEFAULT '',
	project_id TEXT NOT NULL DEFAULT '',
	ref        TEXT NOT NULL DEFAULT '',
	title      TEXT NOT NULL DEFAULT '',
	body       TEXT NOT NULL DEFAULT '',
	reason     TEXT NOT NULL DEFAULT '',
	device     TEXT NOT NULL DEFAULT '',
	normal     INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS away_events_away ON away_events(away_id, at);

-- 订阅需求（R-249 P4）：会话 watch 某条需求，有变动时收到一句话提醒。
-- 实际订阅者 = 这里 off = 0 的行 ∪ 关联这条需求（requirement_sessions）且没结束的会话（隐式订阅，不写行），再去掉 off = 1 的行：
-- 显式退订优先于隐式订阅。mode = all 两档都收；action 只收「要动手」那一档。
CREATE TABLE IF NOT EXISTS req_watches (
	requirement_id TEXT NOT NULL REFERENCES requirements(id) ON DELETE CASCADE,
	session_key    TEXT NOT NULL,
	mode           TEXT NOT NULL DEFAULT 'all', -- all | action
	off            INTEGER NOT NULL DEFAULT 0,  -- 1 = 退订（含退掉因关联而来的隐式订阅）
	created_at     TEXT NOT NULL,
	PRIMARY KEY (requirement_id, session_key)
);
CREATE INDEX IF NOT EXISTS req_watches_session ON req_watches(session_key);

-- 当前安排（R-245）：用户口头交代的临时安排（如「额度紧，做完这几条就停」「这次可以 push」），落成项目上的一条短记录，
-- 接任的会话从这里读到，不靠交接转述。by_session 为空表示用户在网页上加的；状态（生效中 / 已到期 / 已撤销）按 expires_at、revoked_at 推算，不删除，留痕
CREATE TABLE IF NOT EXISTS arrangements (
	id         TEXT PRIMARY KEY,
	seq        INTEGER NOT NULL UNIQUE, -- N-<seq>
	project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
	text       TEXT NOT NULL,
	by_session TEXT NOT NULL DEFAULT '',
	by_title   TEXT NOT NULL DEFAULT '',
	by_role    TEXT NOT NULL DEFAULT '',
	created_at TEXT NOT NULL,
	expires_at TEXT NOT NULL DEFAULT '',
	revoked_at TEXT NOT NULL DEFAULT '',
	revoked_by TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS arrangements_project ON arrangements(project_id, created_at);

-- 每轮回复（R-273）：会话每轮结束（Stop）时的最后一条回复，最长 2 万字，按 Stop 事件存一行；会话详情页按轮显示。
-- 只从上线起记，之前的轮用 Stop 事件里带的摘要用回复兜底。清理跟 events 一致（目前不清理）。
CREATE TABLE IF NOT EXISTS turn_replies (
	event_id    TEXT PRIMARY KEY,
	session_key TEXT NOT NULL,
	turn_id     TEXT NOT NULL DEFAULT '',
	at          TEXT NOT NULL,
	text        TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS turn_replies_session ON turn_replies(session_key, at);

-- 实时可见消息表（R-909）：独立存储公开进展（commentary）与正式答复（final），支持同轮多条答复、无 Stop、
-- 渐进更新同条、乱序恢复与幂等回补；与 turn_replies 共存互不覆盖。
CREATE TABLE IF NOT EXISTS turn_messages (
	id           TEXT PRIMARY KEY,
	session_key  TEXT NOT NULL,
	source_id    TEXT NOT NULL DEFAULT '',
	turn_id      TEXT NOT NULL DEFAULT '',
	instance     TEXT NOT NULL DEFAULT '',
	phase        TEXT NOT NULL DEFAULT 'final',
	seq          INTEGER NOT NULL DEFAULT 0,
	at           TEXT NOT NULL,
	updated_at   TEXT NOT NULL,
	text         TEXT NOT NULL,
	origin       TEXT NOT NULL DEFAULT 'live',
	content_hash TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS turn_messages_session ON turn_messages(session_key, at, seq);
CREATE UNIQUE INDEX IF NOT EXISTS turn_messages_source ON turn_messages(session_key, source_id) WHERE source_id != '';

-- 分享（R-281）：把计划、阶段、需求、会话挂到一个分享上，给熟人 / 团队成员免登录只读访问。
-- 状态（生效中 / 已失效 / 已撤回）按 expires_at、revoked_at 推算；expires_at 为空表示永久。密码可选，所有链接共用（bcrypt）
CREATE TABLE IF NOT EXISTS shares (
	id            TEXT PRIMARY KEY,
	name          TEXT NOT NULL,
	project_id    TEXT REFERENCES projects(id) ON DELETE SET NULL,
	password_hash TEXT NOT NULL DEFAULT '',
	expires_at    TEXT NOT NULL DEFAULT '',
	revoked_at    TEXT NOT NULL DEFAULT '',
	allow_download INTEGER NOT NULL DEFAULT 0, -- 访客能下载素材原文件（R-365），默认关
	created_at    TEXT NOT NULL,
	updated_at    TEXT NOT NULL,
	addr          TEXT NOT NULL DEFAULT '' -- R-636：链接用哪个地址发出：'' 照旧 / share 分享地址 / public 对外地址 / accel 加速地址
);

-- 分享的挂载项：kind = plan | stage | req | session，ref 是计划 / 阶段 / 需求的 ID 或会话键。
-- 资源库（R-365）：asset_batch / asset_cat 的 ref 是「项目 ID/批次名」「项目 ID/类别名」，asset 的 ref 是素材 ID；
-- cap：没开 auto 的单个素材只给到挂上时的最新版本（版本号），开着 auto 时为 0（以后的新版本也给）。
-- auto：包含以后新增的（计划后来新增的阶段和需求、需求后来关联的会话）；excluded：被单独取消，上级的 auto 不会把它带回来
CREATE TABLE IF NOT EXISTS share_items (
	share_id TEXT NOT NULL REFERENCES shares(id) ON DELETE CASCADE,
	kind     TEXT NOT NULL,
	ref      TEXT NOT NULL,
	auto     INTEGER NOT NULL DEFAULT 0,
	excluded INTEGER NOT NULL DEFAULT 0,
	cap      INTEGER NOT NULL DEFAULT 0,
	PRIMARY KEY (share_id, kind, ref)
);

-- 访客链接：每个访客一条，带名字；token 要能随时复制，存原文。撤回后下一次访问即拒绝
-- perm（R-365）：view 只看 / comment 可留言（默认，R-281 起的链接都是它）/ upload 可上传（含留言）；downloads 是下载素材原文件的次数
CREATE TABLE IF NOT EXISTS share_links (
	id            TEXT PRIMARY KEY,
	share_id      TEXT NOT NULL REFERENCES shares(id) ON DELETE CASCADE,
	name          TEXT NOT NULL,
	token         TEXT NOT NULL UNIQUE,
	created_at    TEXT NOT NULL,
	revoked_at    TEXT NOT NULL DEFAULT '',
	last_visit_at TEXT NOT NULL DEFAULT '',
	visits        INTEGER NOT NULL DEFAULT 0,
	perm          TEXT NOT NULL DEFAULT 'comment',
	downloads     INTEGER NOT NULL DEFAULT 0,
	last_download_at TEXT NOT NULL DEFAULT '',
	shared        INTEGER NOT NULL DEFAULT 0, -- R-582：1 = 访客讨论的共用邀请链接
	max_guests    INTEGER NOT NULL DEFAULT 0, -- R-582：共用邀请人数上限（0 = 不限）
	from_link_id  TEXT NOT NULL DEFAULT '',   -- R-582：由哪条共用邀请加入生成的个人链接
	ai_only       INTEGER NOT NULL DEFAULT 0  -- R-633：1 = 从本人链接派生的专属 AI 接入链接（仅用于 AI 加入，不能在网页以本人身份发言）
);
CREATE INDEX IF NOT EXISTS share_links_share ON share_links(share_id);

-- 访客留言（R-281）：访客在分享页上对需求、决策、证据、阶段的留言。先进待收队列（pending），
-- 所有者原样或改写放入（placed，写成需求留言 decision_id）或忽略（ignored）。访客只能写这一张表
CREATE TABLE IF NOT EXISTS share_comments (
	id             TEXT PRIMARY KEY,
	share_id       TEXT NOT NULL REFERENCES shares(id) ON DELETE CASCADE,
	link_id        TEXT NOT NULL DEFAULT '',
	guest_name     TEXT NOT NULL,
	target_kind    TEXT NOT NULL, -- req | dec | evidence | stage
	target_ref     TEXT NOT NULL, -- 需求 ID、决策 ID、证据 ID、阶段 ID
	requirement_id TEXT NOT NULL DEFAULT '', -- 留言所属的需求；挂在阶段上时为空
	plan_id        TEXT NOT NULL DEFAULT '',
	stage_seq      INTEGER NOT NULL DEFAULT 0,
	text           TEXT NOT NULL,
	status         TEXT NOT NULL DEFAULT 'pending',
	decision_id    TEXT NOT NULL DEFAULT '',
	created_at     TEXT NOT NULL,
	handled_at     TEXT NOT NULL DEFAULT '',
	-- 资源库（R-365）：target_kind = asset 时 target_ref 是素材 ID，asset_version 是访客看的版本；
	-- file_id 不为空 = 访客上传的文件（可上传的链接），收下后 placed_as = version 新版本 / attachment 附件，留言放入后 placed_as = review 返工意见；
	-- result_ref 是收下后的版本号 / 附件 ID / 审核记录 ID
	asset_version  INTEGER NOT NULL DEFAULT 0,
	file_id        TEXT NOT NULL DEFAULT '',
	placed_as      TEXT NOT NULL DEFAULT '',
	result_ref     TEXT NOT NULL DEFAULT '',
	-- 挂在模型动作某一帧的留言（R-392）：frame 是 {anim, t, v} 的 JSON，shot_id 是当前画面的截图
	frame          TEXT NOT NULL DEFAULT '',
	shot_id        TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS share_comments_status ON share_comments(status, created_at);
CREATE INDEX IF NOT EXISTS share_comments_link ON share_comments(link_id, created_at);

-- 可交互原型（R-197）：zip 原样存成附件（files），这里记版本、入口、封面和访问令牌。
-- 同一需求下同标题重交（或指定 version_of）即为新版本，lineage 是第 1 版的 ID。
CREATE TABLE IF NOT EXISTS prototypes (
	id             TEXT PRIMARY KEY,
	lineage        TEXT NOT NULL,
	version        INTEGER NOT NULL,
	requirement_id TEXT NOT NULL DEFAULT '',
	title          TEXT NOT NULL,
	entry          TEXT NOT NULL,
	file_id        TEXT NOT NULL,
	cover_id       TEXT NOT NULL DEFAULT '',
	token          TEXT NOT NULL UNIQUE,
	files          INTEGER NOT NULL DEFAULT 0,
	size           INTEGER NOT NULL DEFAULT 0,
	session_key    TEXT NOT NULL DEFAULT '',
	created_at     TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS prototypes_lineage ON prototypes(lineage, version);
CREATE INDEX IF NOT EXISTS prototypes_req ON prototypes(requirement_id, title);

-- 凭据（R-295）：第三方 API 凭据，一条可含多个值（如 API Token + Account ID），一起授权、一次取用。
-- 值用 Hub 的主密钥（AES-256-GCM，主密钥在数据库之外的单独文件里）加密后存进 cipher，库里没有明文；cipher 为空 = 待填写。
-- fields 只存每个值的环境变量名、显示名和获取方式；projects 是授权的项目 ID；allowed 是允许的命令（空 = 不限命令）；
-- disk = 允许写入磁盘；expires_at 为空 = 长期；revoked_at 非空 = 已撤回。request_decision 是最近一次申请的决策 ID。
-- 申请要的项目、有效期、命令只记在 request 里，你保存授权后才写进 projects / expires_at / allowed（申请不能自己扩大已有授权）。
CREATE TABLE IF NOT EXISTS secrets (
	id               TEXT PRIMARY KEY,
	seq              INTEGER NOT NULL DEFAULT 0, -- 稳定编号 S-<seq>（R-326）：取用、申请都认它，改名不影响；唯一索引在迁移后建（老库先补列再回填）
	name             TEXT NOT NULL,
	purpose          TEXT NOT NULL DEFAULT '',
	fields           TEXT NOT NULL DEFAULT '[]',
	cipher           TEXT NOT NULL DEFAULT '',
	projects         TEXT NOT NULL DEFAULT '[]',
	allowed          TEXT NOT NULL DEFAULT '[]',
	disk             INTEGER NOT NULL DEFAULT 0,
	expires_at       TEXT NOT NULL DEFAULT '',
	granted_at       TEXT NOT NULL DEFAULT '',
	revoked_at       TEXT NOT NULL DEFAULT '',
	requirement_id   TEXT NOT NULL DEFAULT '',
	request_decision TEXT NOT NULL DEFAULT '',
	requested_by     TEXT NOT NULL DEFAULT '',
	request          TEXT NOT NULL DEFAULT '', -- 最近一次申请的内容（SecretAsk）：申请方所在项目、建议有效期、要的命令
	last_used_at     TEXT NOT NULL DEFAULT '',
	retired          TEXT NOT NULL DEFAULT '', -- 替换掉的旧值（R-325）：主密钥加密的密文，只用来继续隐去已存记录里的旧值，不能取用
	created_at       TEXT NOT NULL,
	updated_at       TEXT NOT NULL
);

-- 凭据的取用记录与授权变更（R-295），同一条时间线。kind：use 取用（ks secret run）/ write 写入磁盘 /
-- request 会话申请 / amend 会话申请修改授权（R-320，reason 记理由）/ grant 保存并授权 / reject 拒绝申请 / create 新建 / replace 替换值 / edit 修改授权 / regrant 重新授权 / revoke 撤销授权 /
-- plain、sensitive 把某个值标为不敏感 / 敏感（R-318，reason 记显示名）。
-- result（取用）：running 已开始、未上报结果 / ok 已完成 / failed 失败（exit_code）/ denied 已拒绝（reason）。
-- command 存之前已把已知值换成「[已隐去]」，库里不留明文；会话标题、身份是当时的快照；days 是授权时选的有效期（-1 = 不适用，0 = 长期）。
CREATE TABLE IF NOT EXISTS secret_logs (
	id             TEXT PRIMARY KEY,
	secret_id      TEXT NOT NULL REFERENCES secrets(id) ON DELETE CASCADE,
	kind           TEXT NOT NULL,
	at             TEXT NOT NULL,
	session_key    TEXT NOT NULL DEFAULT '',
	session_title  TEXT NOT NULL DEFAULT '',
	session_role   TEXT NOT NULL DEFAULT '',
	requirement_id TEXT NOT NULL DEFAULT '',
	command        TEXT NOT NULL DEFAULT '',
	path           TEXT NOT NULL DEFAULT '',
	result         TEXT NOT NULL DEFAULT '',
	exit_code      INTEGER NOT NULL DEFAULT 0,
	reason         TEXT NOT NULL DEFAULT '',
	note           TEXT NOT NULL DEFAULT '', -- 保存授权 / 拒绝申请时的附言（R-321），已知值已隐去
	days           INTEGER NOT NULL DEFAULT -1,
	finished_at    TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS secret_logs_secret ON secret_logs(secret_id, at);

-- 资源库（R-351）：按项目组织的素材索引。一条素材 = 项目 + 批次 + key（manifest 的 id；独立的图用文件名去扩展名）。
-- kind：part GLB 零件（主文件是 GLB，挂预览图）/ image 独立的图（目录图、概念图、动作对比图，主文件就是图）。
-- status：wip 制作中 / pending 待审 / approved 通过 / rework 返工（状态机见 assets.go 的 AssetCanMove）。
-- seq 是全局编号 A-<seq>；version / latest_id 是最新版本；submitter_* 是最近一次提交素材的人（返工意见送它）：
-- submitter_kind = session 会话（ref 是会话键）/ user 你自己 / guest 分享页上的访客（ref 是访客链接 ID，R-365 预留）；submitter_name 是显示名（会话标题、访客名字）。
CREATE TABLE IF NOT EXISTS assets (
	id             TEXT PRIMARY KEY,
	seq            INTEGER NOT NULL UNIQUE,
	project_id     TEXT NOT NULL,
	batch          TEXT NOT NULL,
	key            TEXT NOT NULL,
	kind           TEXT NOT NULL,
	category       TEXT NOT NULL DEFAULT '',
	grp            TEXT NOT NULL DEFAULT '',
	status         TEXT NOT NULL DEFAULT 'pending',
	version        INTEGER NOT NULL DEFAULT 1,
	latest_id      TEXT NOT NULL DEFAULT '',
	submitter_kind TEXT NOT NULL DEFAULT '',
	submitter_ref  TEXT NOT NULL DEFAULT '',
	submitter_name TEXT NOT NULL DEFAULT '',
	requirement_id TEXT NOT NULL DEFAULT '',
	status_at      TEXT NOT NULL DEFAULT '',
	created_at     TEXT NOT NULL,
	updated_at     TEXT NOT NULL,
	uid            TEXT NOT NULL DEFAULT '',   -- R-376：按 asset.json 推送的素材的稳定 id（带命名空间，如 core:weapon.carbine）；此时 batch 为空、key = uid。旧的按批次推送的条目为空
	batches        TEXT NOT NULL DEFAULT '[]', -- R-376：素材带过的批次（JSON 数组，多值元数据，推送时并入）；旧条目为空数组，批次看 batch
	-- R-380：asset.json 里的具名变体各是一条素材（key = uid = 「素材 id@变体名」，各有版本和审核），parent_id 指向素材本身，variant 是变体名
	-- （素材本身的 variant 是默认变体名）；superseded_by 是取代它的素材 ID（ks asset supersede），superseded_at 是标记时间
	variant        TEXT NOT NULL DEFAULT '',
	parent_id      TEXT NOT NULL DEFAULT '',
	superseded_by  TEXT NOT NULL DEFAULT '',
	superseded_at  TEXT NOT NULL DEFAULT '',
	UNIQUE(project_id, batch, key)
);
CREATE INDEX IF NOT EXISTS assets_project ON assets(project_id, batch, updated_at);

-- 素材的版本：每次内容有变的推送记一版，旧版本连同原文件全部保留（文件在 files 表，按 sha256 去重）。
-- file_id 是主文件（GLB 或独立的图），previews 是预览图（FileRef 列表）；digest 是全部文件 sha256 拼起来的指纹，
-- 与最新版相同的重推不新增版本。size 是尺寸（米，JSON 数组），pixels 是图的像素尺寸，meta 是 manifest 里这一项的原文；
-- submitter_* 是这一版的提交者，含义同 assets。
CREATE TABLE IF NOT EXISTS asset_versions (
	id          TEXT PRIMARY KEY,
	asset_id    TEXT NOT NULL REFERENCES assets(id) ON DELETE CASCADE,
	version     INTEGER NOT NULL,
	push_id     TEXT NOT NULL DEFAULT '',
	batch       TEXT NOT NULL DEFAULT '',
	branch      TEXT NOT NULL DEFAULT '',
	commit_sha  TEXT NOT NULL DEFAULT '',
	file_id     TEXT NOT NULL DEFAULT '',
	previews    TEXT NOT NULL DEFAULT '[]',
	triangles   INTEGER NOT NULL DEFAULT 0,
	budget      INTEGER NOT NULL DEFAULT 0,
	size        TEXT NOT NULL DEFAULT '',
	pixels      TEXT NOT NULL DEFAULT '',
	meta        TEXT NOT NULL DEFAULT '',
	digest      TEXT NOT NULL DEFAULT '',
	submitter_kind TEXT NOT NULL DEFAULT '',
	submitter_ref  TEXT NOT NULL DEFAULT '',
	submitter_name TEXT NOT NULL DEFAULT '',
	created_at  TEXT NOT NULL,
	batches     TEXT NOT NULL DEFAULT '[]', -- R-376：这一版推送时带的批次（JSON 数组）
	source        TEXT NOT NULL DEFAULT '',   -- R-376：来源
	license       TEXT NOT NULL DEFAULT '',   -- R-376：许可
	variants      TEXT NOT NULL DEFAULT '',   -- R-376：asset.json 里具名变体的原文（R-380 再拆成各自的版本与审核）
	variant_label TEXT NOT NULL DEFAULT '',   -- R-701：变体的独立中文短名（variants 里的 label）
	variant_note  TEXT NOT NULL DEFAULT '',   -- R-701：变体与默认变体的差异说明（variants 里的 note）
	UNIQUE(asset_id, version)
);

-- 一次推送的结果（R-351）：daemon 补传重放同一 push_id 时原样返回，不重复记版本。
CREATE TABLE IF NOT EXISTS asset_pushes (
	id         TEXT PRIMARY KEY,
	result     TEXT NOT NULL,
	created_at TEXT NOT NULL
);

-- 项目的素材配置（R-411）：从 .kitestring/assets.json 带来的类别 / 细类中文名，按项目存最新一份。
-- categories 是 JSON（map：类别 key → {name, subtypes: {细类 key: 中文名}}），空表 = 没写中文名。
CREATE TABLE IF NOT EXISTS asset_configs (
	project_id TEXT PRIMARY KEY,
	categories TEXT NOT NULL DEFAULT '{}',
	updated_at TEXT NOT NULL
);

-- 附件按 sha256 去重（R-351）用
CREATE INDEX IF NOT EXISTS files_sha ON files(sha256);

-- 素材的审核记录（R-351 第 4 步）：每次「通过」「返工」记一行，旧的不删（改判也是新的一行）。
-- version 是审核时的最新版本；author_* 是写意见的人：user 你 / session 会话 / guest 分享页访客（R-365 预留，ref 是访客链接 ID），含义同 assets.submitter_*。
-- 意见用 decisions 里 kind = asset_review 的一条送达（decision_id）：sent_to 是收件会话，sent_as = submitter 提交素材的会话 /
-- pm 提交的会话已结束、转给同项目主调度 / 空 = 没有可送达的会话；sent_name 是收件会话当时的标题。
CREATE TABLE IF NOT EXISTS asset_reviews (
	id          TEXT PRIMARY KEY,
	asset_id    TEXT NOT NULL REFERENCES assets(id) ON DELETE CASCADE,
	version     INTEGER NOT NULL,
	verdict     TEXT NOT NULL,
	comment     TEXT NOT NULL DEFAULT '',
	files       TEXT NOT NULL DEFAULT '[]',
	author_kind TEXT NOT NULL DEFAULT '',
	author_ref  TEXT NOT NULL DEFAULT '',
	author_name TEXT NOT NULL DEFAULT '',
	decision_id TEXT NOT NULL DEFAULT '',
	sent_to     TEXT NOT NULL DEFAULT '',
	sent_as     TEXT NOT NULL DEFAULT '',
	sent_name   TEXT NOT NULL DEFAULT '',
	via         TEXT NOT NULL DEFAULT '', -- 访客的意见（R-365）：经由的分享名称
	addend      TEXT NOT NULL DEFAULT '', -- 访客的意见：你放入时写的附言
	created_at  TEXT NOT NULL,
	frame       TEXT NOT NULL DEFAULT '' -- 意见挂在模型动作的哪一帧（R-392）：{anim, t, v} 的 JSON
);
CREATE INDEX IF NOT EXISTS asset_reviews_asset ON asset_reviews(asset_id, created_at);
CREATE INDEX IF NOT EXISTS asset_reviews_decision ON asset_reviews(decision_id);

-- 申请标为已在用（R-393）：--baseline 推送的历史素材先挂在一条申请上，同一次推送提一条批准类决策（decision_id）给用户；
-- 用户批准时整批记为通过（审核记录写明由用户批准的历史导入），拒绝时转为普通待审。push_id 唯一：daemon 补传重放不重复申请。
-- status：pending 等用户批准 / approved 已批准 / rejected 已拒绝。assets.baseline_id 指向素材当前挂着的申请（有新版本时清空）。
CREATE TABLE IF NOT EXISTS asset_baselines (
	id           TEXT PRIMARY KEY,
	push_id      TEXT NOT NULL UNIQUE,
	project_id   TEXT NOT NULL DEFAULT '',
	session_key  TEXT NOT NULL DEFAULT '',
	session_name TEXT NOT NULL DEFAULT '',
	decision_id  TEXT NOT NULL DEFAULT '',
	status       TEXT NOT NULL DEFAULT 'pending',
	created_at   TEXT NOT NULL,
	decided_at   TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS asset_baselines_decision ON asset_baselines(decision_id);
-- 申请里的素材和申请时的版本：批准时只通过仍是这一版、仍在待审 / 制作中的
CREATE TABLE IF NOT EXISTS asset_baseline_items (
	baseline_id TEXT NOT NULL REFERENCES asset_baselines(id) ON DELETE CASCADE,
	asset_id    TEXT NOT NULL REFERENCES assets(id) ON DELETE CASCADE,
	version     INTEGER NOT NULL,
	PRIMARY KEY(baseline_id, asset_id)
);

-- 批量审核（R-393）：一次批量通过 / 返工记一行；这一次的审核记录 asset_reviews.batch_id 指向它，prev_status 是审核前的状态，撤销时还原。
-- author_* 含义同 asset_reviews；undone_at 非空表示已撤销。
CREATE TABLE IF NOT EXISTS asset_review_batches (
	id          TEXT PRIMARY KEY,
	verdict     TEXT NOT NULL,
	comment     TEXT NOT NULL DEFAULT '',
	count       INTEGER NOT NULL DEFAULT 0,
	author_kind TEXT NOT NULL DEFAULT '',
	author_ref  TEXT NOT NULL DEFAULT '',
	author_name TEXT NOT NULL DEFAULT '',
	created_at  TEXT NOT NULL,
	undone_at   TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS asset_review_batches_author ON asset_review_batches(author_kind, author_ref, created_at);

-- 可以批量审素材的会话（R-393 第 4 条）：用户在网页上授权，默认没有；授权后会话可用 ks asset review 批量通过 / 返工本项目的素材
CREATE TABLE IF NOT EXISTS asset_reviewers (
	session_key TEXT PRIMARY KEY,
	granted_at  TEXT NOT NULL
);

-- 素材的附件（R-365）：访客上传、你收下为附件的文件（动画文件、参考视频等），不算版本；version 是收下时的最新版本，submitter_* 含义同 assets
CREATE TABLE IF NOT EXISTS asset_attachments (
	id             TEXT PRIMARY KEY,
	asset_id       TEXT NOT NULL REFERENCES assets(id) ON DELETE CASCADE,
	version        INTEGER NOT NULL DEFAULT 0,
	file_id        TEXT NOT NULL,
	note           TEXT NOT NULL DEFAULT '',
	submitter_kind TEXT NOT NULL DEFAULT '',
	submitter_ref  TEXT NOT NULL DEFAULT '',
	submitter_name TEXT NOT NULL DEFAULT '',
	created_at     TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS asset_attachments_asset ON asset_attachments(asset_id, created_at);

-- 实时推送增量变更日志（R-536）：由触发器自动记下需求与决策的新增 / 修改 / 删除，
-- 网页收到推送后按 since_rev 只取改动条目局部更新缓存；item_id = '*' 表示需整份重拉（如项目改名 / 删除）。
CREATE TABLE IF NOT EXISTS change_log (
	rev     INTEGER PRIMARY KEY AUTOINCREMENT,
	kind    TEXT NOT NULL,
	item_id TEXT NOT NULL,
	deleted INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS change_log_kind_rev ON change_log(kind, rev);

-- 通用连接能力第一期（R-507）：外部事件接收地址（Webhook）、有序分流规则、事件存档、每日拒收计数。
-- hooks 绑定「项目 + slug（来源标识）」；state：pending 待批准 / on 接收中 / off 暂停接收 / revoked 已撤销（不可恢复）。
-- 密钥明文进凭据库（secret_id 指向 secrets.id）；这里只存 SHA-256 哈希用于鉴权，换密钥后旧哈希保留 24 小时宽限。
CREATE TABLE IF NOT EXISTS hooks (
	id                     TEXT PRIMARY KEY,
	project_id             TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
	slug                   TEXT NOT NULL,
	name                   TEXT NOT NULL,
	description            TEXT NOT NULL DEFAULT '',
	state                  TEXT NOT NULL DEFAULT 'pending', -- pending | on | off | revoked
	token                  TEXT NOT NULL DEFAULT '',
	secret_id              TEXT NOT NULL DEFAULT '',
	secret_hash            TEXT NOT NULL DEFAULT '',
	prev_secret_hash       TEXT NOT NULL DEFAULT '',
	prev_secret_until      TEXT NOT NULL DEFAULT '',
	secret_rotated_at      TEXT NOT NULL DEFAULT '',
	types_json             TEXT NOT NULL DEFAULT '[]',
	attachment_policy_json TEXT NOT NULL DEFAULT '{}',
	event_retention_days   INTEGER NOT NULL DEFAULT 90,
	file_retention_days    INTEGER NOT NULL DEFAULT 30,
	rate_limit_per_min     INTEGER NOT NULL DEFAULT 60,
	body_max_bytes         INTEGER NOT NULL DEFAULT 16384,
	request_decision_id    TEXT NOT NULL DEFAULT '',
	requested_by           TEXT NOT NULL DEFAULT '',
	requested_by_role      TEXT NOT NULL DEFAULT '',
	requested_by_title     TEXT NOT NULL DEFAULT '',
	approved_at            TEXT NOT NULL DEFAULT '',
	revoked_at             TEXT NOT NULL DEFAULT '',
	created_at             TEXT NOT NULL,
	updated_at             TEXT NOT NULL,
	addr                   TEXT NOT NULL DEFAULT '' -- R-622：用哪个地址接收：'' / share 分享地址、public 对外地址、accel 加速地址
);
CREATE INDEX IF NOT EXISTS hooks_project ON hooks(project_id, created_at);
CREATE UNIQUE INDEX IF NOT EXISTS hooks_project_slug_live ON hooks(project_id, slug) WHERE state != 'revoked';
CREATE UNIQUE INDEX IF NOT EXISTS hooks_token ON hooks(token) WHERE token != '';

-- 分流规则（R-507 / D-8766 / D-8797）：按 sort_order 升序匹配，命中第一条生效规则即执行；待批准或被拒绝的唤醒规则视为不存在。
-- actions_json：["archive"|"wake_pm"|"wake_aide"|"wake_wait"]；level_gte = 1 表示「该级别及以上」。不产生任何需求。
CREATE TABLE IF NOT EXISTS hook_rules (
	id               TEXT PRIMARY KEY,
	hook_id          TEXT NOT NULL REFERENCES hooks(id) ON DELETE CASCADE,
	sort_order       INTEGER NOT NULL DEFAULT 0,
	event_type       TEXT NOT NULL,
	level            TEXT NOT NULL DEFAULT '',
	level_gte        INTEGER NOT NULL DEFAULT 0,
	actions_json     TEXT NOT NULL DEFAULT '["archive"]',
	has_wake         INTEGER NOT NULL DEFAULT 0,
	approval_state   TEXT NOT NULL DEFAULT '', -- '' | pending | approved | rejected
	decision_id      TEXT NOT NULL DEFAULT '',
	created_by       TEXT NOT NULL DEFAULT '',
	created_by_role  TEXT NOT NULL DEFAULT '',
	created_by_title TEXT NOT NULL DEFAULT '',
	created_at       TEXT NOT NULL,
	updated_at       TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS hook_rules_hook ON hook_rules(hook_id, sort_order, created_at);
CREATE INDEX IF NOT EXISTS hook_rules_decision ON hook_rules(decision_id) WHERE decision_id != '';

-- 外部事件（R-507 / D-8797）：独立存表、不产生需求；编号 E-<seq>；同去重键合并计次与最近时间；按连接保留期到期自动清理。
CREATE TABLE IF NOT EXISTS hook_events (
	id               TEXT PRIMARY KEY,
	seq              INTEGER NOT NULL UNIQUE, -- E-<seq>
	hook_id          TEXT NOT NULL REFERENCES hooks(id) ON DELETE CASCADE,
	project_id       TEXT NOT NULL,
	event_type       TEXT NOT NULL,
	level            TEXT NOT NULL,
	level_index      INTEGER NOT NULL DEFAULT 0,
	level_count      INTEGER NOT NULL DEFAULT 3,
	title            TEXT NOT NULL,
	body             TEXT NOT NULL DEFAULT '',
	dedup_key        TEXT NOT NULL DEFAULT '',
	correlation_id   TEXT NOT NULL DEFAULT '',
	source_user      TEXT NOT NULL DEFAULT '',
	extra_json       TEXT NOT NULL DEFAULT '{}',
	occurred_at      TEXT NOT NULL,
	first_seen_at    TEXT NOT NULL,
	last_seen_at     TEXT NOT NULL,
	count            INTEGER NOT NULL DEFAULT 1,
	status           TEXT NOT NULL DEFAULT 'new', -- new | viewed | ignored
	woke_summary     TEXT NOT NULL DEFAULT '',
	last_woke_at     TEXT NOT NULL DEFAULT '',
	logs_json        TEXT NOT NULL DEFAULT '[]',
	files_json       TEXT NOT NULL DEFAULT '[]',
	expires_at       TEXT NOT NULL,
	files_expires_at TEXT NOT NULL DEFAULT '',
	created_at       TEXT NOT NULL,
	updated_at       TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS hook_events_hook_last ON hook_events(hook_id, last_seen_at);
CREATE INDEX IF NOT EXISTS hook_events_proj_last ON hook_events(project_id, last_seen_at);
CREATE INDEX IF NOT EXISTS hook_events_dedup ON hook_events(hook_id, dedup_key) WHERE dedup_key != '';
CREATE INDEX IF NOT EXISTS hook_events_expires ON hook_events(expires_at);
CREATE INDEX IF NOT EXISTS hook_events_files_expires ON hook_events(files_expires_at) WHERE files_expires_at != '';

-- 每日拒收计数（R-507）：按接收地址、日期、错误码与原因明细累计，供卡片与详情显示。
CREATE TABLE IF NOT EXISTS hook_rejections (
	hook_id    TEXT NOT NULL REFERENCES hooks(id) ON DELETE CASCADE,
	day        TEXT NOT NULL, -- YYYY-MM-DD (UTC)
	code       TEXT NOT NULL,
	reason     TEXT NOT NULL,
	count      INTEGER NOT NULL DEFAULT 0,
	updated_at TEXT NOT NULL,
	PRIMARY KEY (hook_id, day, code, reason)
);
CREATE INDEX IF NOT EXISTS hook_rejections_day ON hook_rejections(day);

-- 访客讨论（R-556 / D-8998 / D-9021）：讨论是独立对象，访客入口借用分享，一个讨论绑定一个分享（只有内部会话的讨论不绑分享）。
-- 讨论负责参与者、讨论背景（对外 / 内部）、消息记录与暂停状态；分享负责邀请链接、访客能看的内容、到期与撤回。
-- status：pending 待批准（会话提的分享申请，request_* 列是申请内容）/ active 进行中 / ended 已结束（分享到期、撤回或你结束）。
CREATE TABLE IF NOT EXISTS discussions (
	id               TEXT PRIMARY KEY,
	seq              INTEGER NOT NULL UNIQUE, -- T-<seq>
	project_id       TEXT NOT NULL DEFAULT '',
	share_id         TEXT NOT NULL DEFAULT '',
	title            TEXT NOT NULL,
	bg_public        TEXT NOT NULL DEFAULT '',
	bg_internal      TEXT NOT NULL DEFAULT '',
	status           TEXT NOT NULL DEFAULT 'active',
	paused           INTEGER NOT NULL DEFAULT 0, -- 连续 AI 发言达上限，@ 唤醒暂停
	ai_streak        INTEGER NOT NULL DEFAULT 0, -- 连续 AI 发言条数
	last_seq         INTEGER NOT NULL DEFAULT 0, -- 最后一条消息的序号
	last_message_at  TEXT NOT NULL DEFAULT '',
	ended_at         TEXT NOT NULL DEFAULT '',
	ended_reason     TEXT NOT NULL DEFAULT '', -- expired / revoked / closed
	decision_id      TEXT NOT NULL DEFAULT '', -- 分享申请的决策
	requested_by     TEXT NOT NULL DEFAULT '', -- 申请的会话
	request_json     TEXT NOT NULL DEFAULT '', -- 申请内容（分享内容、参与会话、访客、有效期、你的原话）
	idle_minutes     INTEGER NOT NULL DEFAULT 30, -- 外部 AI 只等与自己有关的消息时，这么久没人 @ 它就停止等待（第八节）
	ai_pause_after   INTEGER NOT NULL DEFAULT 10, -- 连续 AI 发言上限，达到后暂停 @ 唤醒；0 表示不限（R-689）
	created_at       TEXT NOT NULL,
	updated_at       TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS discussions_share ON discussions(share_id) WHERE share_id != '';
CREATE INDEX IF NOT EXISTS discussions_decision ON discussions(decision_id) WHERE decision_id != '';

-- 讨论的参与者：owner 你本人 / session 参与讨论的会话 / guest 访客（每位访客一条分享链接，令牌即链接的 token）。
CREATE TABLE IF NOT EXISTS discussion_members (
	id               TEXT PRIMARY KEY,
	discussion_id    TEXT NOT NULL REFERENCES discussions(id) ON DELETE CASCADE,
	kind             TEXT NOT NULL, -- owner / session / guest
	session_key      TEXT NOT NULL DEFAULT '',
	link_id          TEXT NOT NULL DEFAULT '',
	invite_link_id   TEXT NOT NULL DEFAULT '', -- R-582：经哪条共用邀请加入（个人专属邀请为空）
	origin_link_id   TEXT NOT NULL DEFAULT '', -- R-589：专属邀请的根链接 ID（撤回专属邀请时连同名下人与 AI 一起失效）
	parent_id        TEXT NOT NULL DEFAULT '', -- R-589：专属邀请下 AI 归属的本人参与者 ID
	is_ai            INTEGER NOT NULL DEFAULT 0, -- R-589：访客侧是否通过接口接入的 AI（网页加入为 0，接口加入为 1）
	tool             TEXT NOT NULL DEFAULT '', -- R-589：访客 AI 所用工具名（如 Codex、Claude Code）
	owner_name       TEXT NOT NULL DEFAULT '', -- R-589：访客 AI 声明的归属人称呼（共享链接下按同名挂到对应人下方）
	invite_name      TEXT NOT NULL DEFAULT '', -- 访客：邀请时的名字
	name             TEXT NOT NULL DEFAULT '', -- @ 名（访客起名前为空）
	model            TEXT NOT NULL DEFAULT '',
	color            INTEGER NOT NULL DEFAULT 0,
	joined_at        TEXT NOT NULL DEFAULT '',
	removed_at       TEXT NOT NULL DEFAULT '', -- 会话被移出 / 访客被撤回
	read_seq         INTEGER NOT NULL DEFAULT 0, -- 读到的序号（你和会话）
	last_seen_at     TEXT NOT NULL DEFAULT '',
	created_at       TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS discussion_members_disc ON discussion_members(discussion_id);
CREATE INDEX IF NOT EXISTS discussion_members_session ON discussion_members(session_key) WHERE session_key != '';
CREATE INDEX IF NOT EXISTS discussion_members_link ON discussion_members(link_id) WHERE link_id != '';

-- 讨论消息：每个讨论内序号递增；kind = text 发言 / system 纸鸢记录（加入、暂停、继续、移出、结束……）。
CREATE TABLE IF NOT EXISTS discussion_messages (
	discussion_id    TEXT NOT NULL REFERENCES discussions(id) ON DELETE CASCADE,
	seq              INTEGER NOT NULL,
	member_id        TEXT NOT NULL DEFAULT '',
	kind             TEXT NOT NULL DEFAULT 'text',
	sys              TEXT NOT NULL DEFAULT '', -- system 消息的类别
	text             TEXT NOT NULL DEFAULT '',
	files_json       TEXT NOT NULL DEFAULT '[]',
	mentions_json    TEXT NOT NULL DEFAULT '[]', -- 被 @ 的参与者 ID
	via              TEXT NOT NULL DEFAULT '', -- web 网页 / agent 接口（会话、外部 AI）
	created_at       TEXT NOT NULL,
	PRIMARY KEY (discussion_id, seq)
);

-- 推进受阻告警（R-642）：系统层面受阻（附件目录不可读等）或项目有待推进需求但无在线主调度 / 长时间未指派时记一行；
-- 同一次受阻按 dedup_key 保持一条 active 记录，首次推送记下 notified_at（重启不重复推）；恢复后标为 resolved 自动从「待处理」消失。
CREATE TABLE IF NOT EXISTS stall_alerts (
	id            TEXT PRIMARY KEY,
	kind          TEXT NOT NULL,              -- storage | no_pm | idle_pm
	dedup_key     TEXT NOT NULL,              -- storage | no_pm:<project_id> | idle_pm:<project_id>
	project_id    TEXT NOT NULL DEFAULT '',   -- 系统级为空；项目级填项目 ID
	title         TEXT NOT NULL,
	summary       TEXT NOT NULL DEFAULT '',
	detail        TEXT NOT NULL DEFAULT '',
	action_hint   TEXT NOT NULL DEFAULT '',
	req_codes     TEXT NOT NULL DEFAULT '[]', -- JSON []string
	status        TEXT NOT NULL DEFAULT 'active', -- active | resolved
	notified_at   TEXT NOT NULL DEFAULT '',
	created_at    TEXT NOT NULL,
	updated_at    TEXT NOT NULL,
	resolved_at   TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS stall_alerts_status ON stall_alerts(status, dedup_key);

-- 无进展提醒的暂停（R-679）：主调度、主助理写理由暂停对某个会话的无进展提醒；会话状态变了（state / state_since 与记下时不同）自动作废
CREATE TABLE IF NOT EXISTS stall_mutes (
	session_key TEXT PRIMARY KEY,
	by_key      TEXT NOT NULL DEFAULT '',
	by_role     TEXT NOT NULL DEFAULT '',
	reason      TEXT NOT NULL DEFAULT '',
	at          TEXT NOT NULL DEFAULT '',
	state       TEXT NOT NULL DEFAULT '',
	state_since TEXT NOT NULL DEFAULT ''
);

-- 按申请压缩上下文请求（R-904）：持久化每条 session_compact 申请的状态、绑定实例、轮次、检查点基线与确认结果。
-- 每个会话实例同时最多一条活跃请求，按 request_id 幂等去重；不存对话正文或凭据。
CREATE TABLE IF NOT EXISTS compact_requests (
	request_id                TEXT PRIMARY KEY,
	session_key               TEXT NOT NULL,
	device_id                 TEXT NOT NULL DEFAULT '',
	project_id                TEXT NOT NULL DEFAULT '',
	instance                  TEXT NOT NULL DEFAULT '',
	apply_turn                INTEGER NOT NULL DEFAULT 0,
	status                    TEXT NOT NULL,
	source                    TEXT NOT NULL DEFAULT 'agent',
	focus                     TEXT NOT NULL DEFAULT '',
	keep_files                TEXT NOT NULL DEFAULT '[]',
	next_step                 TEXT NOT NULL DEFAULT '',
	base_checkpoint_step      INTEGER NOT NULL DEFAULT -1,
	base_max_step             INTEGER NOT NULL DEFAULT -1,
	confirmed_checkpoint_step INTEGER NOT NULL DEFAULT -1,
	exemption_armed           INTEGER NOT NULL DEFAULT 0,
	compaction_counted        INTEGER NOT NULL DEFAULT 0,
	reason                    TEXT NOT NULL DEFAULT '',
	created_at                TEXT NOT NULL,
	accepted_at               TEXT NOT NULL DEFAULT '',
	started_at                TEXT NOT NULL DEFAULT '',
	confirmed_at              TEXT NOT NULL DEFAULT '',
	recovered_at              TEXT NOT NULL DEFAULT '',
	updated_at                TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS compact_requests_session ON compact_requests(session_key, created_at);
CREATE INDEX IF NOT EXISTS compact_requests_status ON compact_requests(status, updated_at);

-- 统一会话工作区的用户偏好与跨端单调已读游标（R-905）：按登录主体 × 会话实例隔离，游标只前进不倒退。
CREATE TABLE IF NOT EXISTS session_prefs (
	principal      TEXT NOT NULL,
	session_key    TEXT NOT NULL,
	pinned         INTEGER NOT NULL DEFAULT 0,
	pinned_at      TEXT NOT NULL DEFAULT '',
	read_cursor_at TEXT NOT NULL DEFAULT '',
	updated_at     TEXT NOT NULL,
	PRIMARY KEY (principal, session_key)
);
CREATE INDEX IF NOT EXISTS session_prefs_principal ON session_prefs(principal, pinned, pinned_at);
