# R-903：Antigravity（agy）ACP 原生上下文压缩与恢复隔离验证报告

- **验证日期**：2026-12-18
- **宿主与工具基线**：`agy 1.6.0`（`Antigravity ACP Server 1.6.0`，ACP `protocolVersion: 1`）、`ks 0.9.1-3-g0954fd3`、macOS `darwin/arm64`
- **仓库工作树**：`codex/r903-agy-compact`（基线 `0954fd3`；未改动任何生产代码、R-902 逻辑或只读副本 `docs/context-compact-design.md`）
- **测试模型**：主验证使用 `gemini-4-hydrogen-low`（通过 `session/set_model` 显式切换以节省额度）；默认新建/重连模型为 `gemini-4-neon-high`；未使用任何真实 Codex 或 Claude 模型。
- **隔离与安全基线**：
  - 独立空工作区（`$TMPDIR` 下临时目录）+ 独立纸鸢环境（临时 `KS_HOME`、临时 SQLite Hub、临时 Daemon），真实 `~/.kitestring` 与生产 Hub 零事件泄漏（全部 workspace hook 均实测 `ks_home_isolated=true`，验证后真实 `ks team sessions` 无测试会话残留）。
  - 启动 `agy acp --stdio` **未传入 `--dangerously-skip-permissions`**，保持安全确认开启，测试客户端对 `session/request_permission` 默认拒绝、仅对本用例白名单无害命令回 `allow_once`。
  - 仅使用官方 `agy acp --stdio` 接口与本机已有登录，未读取/复制凭据、未修改全局配置、未向任何在用会话发送 `/compact`、未另派 Agent。
  - 验证结束后已使用官方 `agy conversations clean --yes <id>` 仅清理本次创建的 5 个临时测试会话，并清理全部临时目录。

---

## 一、核心结论

1. **原生压缩成立（有严格前提）**：在 `agy 1.6.0` ACP 下，对**至少完成 1 轮模型回复**的会话发送独立的裸 `"/compact"`，会**真实触发原生压缩并向 `transcript.jsonl` 写入新的 `source="SYSTEM", type="CHECKPOINT", status="DONE"` 步骤**，且**不额外启动模型续写轮次**，压缩后原会话仍可正常接收后续消息。
2. **ACP 协议层无专用压缩完成事件**：`agy 1.6.0` ACP 在压缩期间**不会**发出任何压缩专用 `session/update`（仅发出 `usage_update`），`session/prompt` 返回的仍是普通 `{"stopReason":"end_turn", "usage":{...}}`。仅凭 `available_commands_update` 含 `compact`、RPC 返回 `end_turn`、收到 `Stop` 或 token 变化，**均不足以确认压缩成功**。
3. **仅推荐最小可控模式（等 R-902 合入后才可接入）**：
   - **唯一可作为第一期受控自动压缩候选的模式**：纸鸢 ACP 托管会话、**至少 1 轮回复**、**真正空闲（`mp.prompts == 0` 且 `fullyIdle == true`，无在跑后台任务/`ks wait`/活跃子任务）**、**裸 `"/compact"`** + **以同会话 `transcript.jsonl` 新增可归属 `SYSTEM/CHECKPOINT` 步骤为硬判据**（辅以裸压缩特有的 `Stop(terminationReason="TERMINAL_CUSTOM_HOOK")` 且无 `PostInvocation`）。
   - **明确禁止自动启用的场景**：空会话（直通模型不压缩）、忙碌插话（`inTurn=true` 时发 `/compact` 会立即 supersede 前轮 RPC 并在当前工具结束后用 `TERMINAL_CUSTOM_HOOK` **截断丢失前轮回复**）、存在活跃子任务（本次按约束未测，保持禁用）、带引导词 `/compact <text>`（多开一轮模型执行文本，语义混杂且 `Stop` 为普通 `NO_TOOL_CALL`）、存在在跑 `ks wait` 且未做单次待命豁免/协调的场景（`session/prompt` 会被后台 `ks wait` 持续阻塞直至等待结束）。
4. **发现两处现有纸鸢观测逻辑缺口（接入前必须修复）**：
   - `internal/daemon/agy.go` 的 `foldAgyPreInvocationLocked` 在 `PreInvocation` 时运行——早于 `CHECKPOINT` 落盘，导致压缩当轮 Hub `compactions` 仍为 0（滞后到下一轮才加 1）；且若仅凭 `strings.HasPrefix(checkSlash, "/compact")` 判定，在空会话直通或取消路径下存在误判风险。
   - `internal/daemon/agy.go` 的 `agyReplyFromTail` 在裸 `/compact` 的 `Stop` 触发时，会越过 `SYSTEM/CHECKPOINT` 向前抓到**上一轮**的 `PLANNER_RESPONSE`，把上一轮的回答错误记成 `/compact` 这一轮的回复（隔离 Hub `/turns` 已实测复现）。

---

## 二、可复现步骤

可复用显式启用夹具位于 `internal/e2e/agy_acp_compact_real_test.go`（未设环境变量时自动 `t.Skip`，不影响常规 `go test ./...`）：

```bash
# 1. 确认默认跳过（不触碰真实 agy）
go test ./internal/e2e -run TestAgyACPCompactRealIsolated -v

# 2. 阶段探测（仅 initialize + session/new + available_commands_update + 空会话裸 /compact）
KS_E2E_AGY_ACP_COMPACT=1 KS_E2E_AGY_ACP_STAGE=probe \
  go test ./internal/e2e -run TestAgyACPCompactRealIsolated -v -count=1 -timeout 3m

# 3. 核心路径（基线 + MCP + 角色 + 普通文字对照 + plan 模式下裸 /compact + 压后恢复 + 带词 /compact + session/resume + session/load）
KS_E2E_AGY_ACP_COMPACT=1 KS_E2E_AGY_ACP_STAGE=core \
  go test ./internal/e2e -run TestAgyACPCompactRealIsolated -v -count=1 -timeout 5m

# 4. 并发与边界路径（空会话带词 /compact + session/cancel 取消 + 审批 + 忙碌插话 /compact + 后台任务跨压回调 + 常驻 dev / stopGuard / ks wait 冲突与唤醒）
KS_E2E_AGY_ACP_COMPACT=1 KS_E2E_AGY_ACP_STAGE=concurrency \
  go test ./internal/e2e -run TestAgyACPCompactRealIsolated -v -count=1 -timeout 6m

# 5. 全量一键复现（默认模型 gemini-4-hydrogen-low，可用 KS_E2E_AGY_ACP_MODEL 覆盖）
KS_E2E_AGY_ACP_COMPACT=1 \
  go test ./internal/e2e -run TestAgyACPCompactRealIsolated -v -count=1 -timeout 10m
```

测试结束时 `t.Cleanup` 自动关闭所有子进程、执行 `agy conversations clean --yes <本次新建的 sessionId...>` 清理测试会话并删除临时目录。

---

## 三、脱敏事件序列与关键证据

以下会话 ID 均已脱敏为 `<SID-PROBE>` / `<SID-CORE>` / `<SID-EMPTY-G>` / `<SID-CONC>`，本机路径脱敏为 `<HOME>` / `<TMP>`。

### 3.1 握手、配置项与 `available_commands_update`

- `initialize` 返回：
  - `agentInfo`: `{"name":"Antigravity ACP Server","version":"1.6.0"}`
  - `agentCapabilities`: `loadSession: true`、`sessionCapabilities: {resume, close, load, list, additionalDirectories, fork}`、`promptCapabilities: {image, audio, embeddedContext}`、`mcpCapabilities: {http: true}`、`_meta.antigravity: {tier, systemPrompt.append, autoReview, turnUsage}`。
- `session/new` 返回：
  - `models.currentModelId = "gemini-4-neon-high"`（共 19 个可选模型）。
  - `modes.currentModeId = "default"`（可选 `default` / `accept-edits` / `auto` / `plan`）。
  - `configOptions` 仅有 `model`、`thought_level`、`mode` 三项——**确认不存在原生自动压缩阈值配置接口**。
- `session/new` 后异步收到 2 条 `session/update`（此时无任何 hook 触发）：
  1. `available_commands_update`（16 项）：明确包含 `{"name":"compact","description":"Compact the conversation now (summarize history to free up the context window)."}`（其余含 `goal`, `schedule`, `browser`, `plan`, `grill-me`, `teamwork`, `learn`, `boost`, `usage` 及已加载 skills）。
  2. `usage_update`：`{"used":0,"size":1048576}`。
- `session/set_model("gemini-4-hydrogen-low")` 后收到 `config_option_update` + `available_commands_update`（仍含 `compact`）。
- **结论**：`available_commands_update` 在空会话、切模型后、`session/resume` 后、`session/load` 后均稳定列出 `compact`，不会因空会话而隐藏。

### 3.2 失败路径 1：空会话（0 轮模型回复前）裸 `/compact` 与带引导词 `/compact`

**A. 空会话裸 `/compact`（`<SID-PROBE>`）**
1. 发送 `session/prompt`: `[{"type":"text","text":"/compact"}]`
2. ACP 返回：`stopReason="end_turn"`, `usage={in:11476, out:197, total:11673}`
3. ACP 通知：`session_info_update` → `agent_message_chunk`（模型普通回答：“`/compact` 是客户端侧的斜杠命令……它这次作为普通文本发给了模型，没有被客户端拦截执行；另外当前对话本身没有历史上下文需要压缩。”）→ `usage_update(used=11673)`
4. Hook 序列：`SessionStart` → `PreInvocation(initialNumSteps=1)` → `PostInvocation` → `Stop(terminationReason="NO_TOOL_CALL", fullyIdle=true)`
5. `transcript.jsonl`（2 行，**`checkpoints=0`**）：`step=0 USER_INPUT("/compact")` → `step=1 MODEL/PLANNER_RESPONSE`
6. Hub 状态：`turns=1, compactions=0`

**B. 空会话带引导词 `/compact 不要调用工具，只回复一行 EMPTY_GUIDED_OK。`（`<SID-EMPTY-G>`）**
1. ACP 返回：`stopReason="end_turn"`, `usage={in:11432, out:49, total:11481}`；`agent_message_chunk` 直接回复 `EMPTY_GUIDED_OK`
2. Hook 序列：`SessionStart` → `PreInvocation` → `PostInvocation` → `Stop(terminationReason="NO_TOOL_CALL", fullyIdle=true)`
3. `transcript.jsonl`（2 行，**`checkpoints=0`**）：`step=0 USER_INPUT` → `step=1 MODEL/PLANNER_RESPONSE("EMPTY_GUIDED_OK")`
4. **结论**：0 轮模型回复前，裸 `/compact` 和带引导词 `/compact` **均不执行压缩**，直接作为普通用户输入交给模型执行。

### 3.3 对照路径：普通文字句中出现 `/compact`（`<SID-CORE>` Turn 2）

1. 发送：`"普通文字对照，不要调用工具：简短说明 /compact 出现在句子中间时不是斜杠命令，结尾写 CONTROL_OK。"`
2. ACP 返回：`stopReason="end_turn"`, `usage={in:2169, cr:9621, out:66, total:11856}`；`agent_message_chunk` 正常回复并含 `CONTROL_OK`。
3. Hook 序列：`PreInvocation(initialNumSteps=5)` → `PostInvocation` → `Stop(terminationReason="NO_TOOL_CALL", fullyIdle=true)`。
4. `transcript.jsonl`（**`checkpoints=0`**）：`step=4 USER_INPUT` → `step=5 MODEL/PLANNER_RESPONSE`。
5. **实测细节**：`agy` 在 `transcript.jsonl` `step=4` 和 hook `lastUserInput` 末尾自动附带了一段 `/compact`（原文变成 `...CONTROL_OK。/compact`，而 `session/load` 回放的 `user_message_chunk` 保持原文无后缀）；但因不在开头，未触发压缩（`checkpoints=0`, `compactions=0`）。

### 3.4 成功路径 1：≥1 轮回复后的裸 `/compact` 与压后恢复（`<SID-CORE>` Turn 3 → Turn 4）

前置状态：`Turn 1` 已记住暗号 `R903-ALPHA` 并调用隔离 MCP `kitestring_kitestring/team`（返回 `项目「empty-workspace」`），已登记隔离 Hub 角色 `advisor`，且已通过 `session/set_mode("plan")` 切至 `plan` 模式。

**Turn 3：发送裸 `"/compact"`（耗时 `4.153s`）**
1. ACP 返回：`stopReason="end_turn"`, `usage={in:3653, cr:9741, out:780, thought:37, total:14174}`（摘要生成调用的 token 用量）。
2. ACP 通知（共 **1 条**）：仅 `usage_update(used=14174, size=1048576)`；**无 `agent_message_chunk`，无 `agent_thought_chunk`，无任何压缩专用通知**。
3. Hook 序列（共 **2 条**）：
   - `PreInvocation(initialNumSteps=7, invocationNum=0, lastUserInput="/compact")`
   - **无 `PostInvocation`**
   - `Stop(terminationReason="TERMINAL_CUSTOM_HOOK", fullyIdle=true, executionNum=0, continuationActive=false)`
4. `transcript.jsonl`（8 行，**`checkpoints=1`**）：
   - `step=6`: `src=USER_EXPLICIT, type=USER_INPUT, content="<USER_REQUEST> /compact </USER_REQUEST>..."`
   - `step=7`: **`src=SYSTEM, type=CHECKPOINT, status=DONE, in=3653, cr=9741, out=780, content="# Resuming from a compaction ..."`**
   - **无后续 `PLANNER_RESPONSE`**（在检查点后干净停住）。
5. Hub 观测到的两个问题：
   - 此时 Hub `compactions` 仍为 `0`（因为 `PreInvocation` 发生在 `step=7` 写入之前）。
   - Hub `/turns` 将 Turn 3（`prompt="/compact"`）的 `reply` 错填为 Turn 2 的旧回复（`agyReplyFromTail` 越过 `CHECKPOINT` 向前抓取了 `step=5`）。

**Turn 4：压后继续发普通消息（保持 `plan` 模式，耗时 `4.882s`）**
1. 发送询问暗号、调用 MCP `team`、核对工作目录的短消息。
2. 状态延续核实：
   - **`sessionId`**：不变（`<SID-CORE>`）。
   - **权限模式**：`plan` 模式**完整保留**（`step=8` 与 `lastUserInput` 自动带 `/plan ` 前缀）。
   - **角色与重投**：Turn 4 的 `PreInvocation` 检测到 `step=7 CHECKPOINT`，隔离 Hub `compactions` 变为 `1`，`role="advisor"` 保留，并通过 `step=9 (SYSTEM_SDK/SYSTEM_MESSAGE)` 成功重投了 `【Antigravity（agy）环境提示】` 与角色说明。
   - **记忆 / MCP / 工作目录**：模型准确答出 `R903-ALPHA`、成功调用隔离 MCP `kitestring_kitestring/team`、工作目录仍在 `empty-workspace`，回复 `POST_BARE_OK`。
   - **Token 变化观察**：本次短会话压前 `11856` → 压后首轮 `16603` / `16847`（因短对话中检查点模板 + 重投系统提示词大于原 2 轮正文），**直接证伪“以 token 下降作为压缩成功判据”**。

### 3.5 对比路径：带无害引导词 `/compact <text>`（`<SID-CORE>` Turn 5）

1. 切回 `default` 模式后发送：`"/compact 请在摘要中保留暗号 R903-ALPHA；不要调用工具，完成后只回复一行 GUIDED_COMPACT_OK。"`（耗时 `7.007s`）。
2. ACP 通知（共 4 条）：
   - 第 1 次 `usage_update(used=19500)`（对应 `step=15 CHECKPOINT` 摘要调用）
   - `agent_message_chunk`：`"GUIDED_COMPACT_OK"`（**多开了 1 次模型回复轮次**）
   - 第 2 次 `usage_update(used=12534, turnUsage.totalTokens=32034)`（对应 `step=16 PLANNER_RESPONSE`）
3. Hook 序列：`PreInvocation(initialNumSteps=14)` → **`PostInvocation`** → `Stop(terminationReason="NO_TOOL_CALL", fullyIdle=true)`（与普通回答完全同形）。
4. `transcript.jsonl`（17 行，**`checkpoints=2`**）：`step=13 USER_INPUT` → `step=14 SYSTEM_SDK` → `step=15 SYSTEM/CHECKPOINT` → `step=16 MODEL/PLANNER_RESPONSE("GUIDED_COMPACT_OK")`。
5. **结论**：确实生成新 `CHECKPOINT`，但同时把引导文本作为下一轮请求直接交给模型执行，且 `Stop` 为普通 `NO_TOOL_CALL`，存在提示词注入与额外动作风险，**第一期不应默认启用**。

### 3.6 重连路径：`session/resume` vs `session/load`（`<SID-CORE>` 关闭重启）

关闭 `c1` 前已切至 `plan` 模式且模型为 `gemini-4-hydrogen-low`。

- **新进程 `c2` 调用 `session/resume(sid=<SID-CORE>)`**：
  - 返回 `modes.currentModeId = "default"`、`models.currentModelId = "gemini-4-neon-high"` —— **实测确认 `session/resume` 同时重置 `mode` 与 `model` 为默认值！**
  - 异步通知（2 条）：`session_info_update` + `available_commands_update`（仍含 `compact`）；**无历史回放、无 `usage_update`、无 hook 触发**。
  - 紧接着发 Turn 6（未重设 model）：实际以 `gemini-4-neon-high` 执行，首次重读 lazy MCP schema 后成功调用 `kitestring_kitestring/team`，准确回忆 `R903-ALPHA` 并回复 `RESUME_OK R903-ALPHA`；`PreInvocation` 同时识别新实例与 `step=15 CHECKPOINT`，重投角色提示（`step=18`），Hub `compactions` 升至 `2`。
- **新进程 `c3` 调用 `session/load(sid=<SID-CORE>)`（0 轮模型调用）**：
  - 同样将 `mode` 重置为 `default`、`model` 重置为 `gemini-4-neon-high`。
  - 异步回放完整历史（21 条通知：`user_message_chunk`, `tool_call`, `agent_thought_chunk`, `agent_message_chunk`）+ `available_commands_update`（含 `compact`）+ `usage_update(used=15882)` + `session_info_update`；**注意：不回放 `CHECKPOINT` 步骤**，也不触发 hook。

### 3.7 失败/恢复路径 2：取消 `/compact`（`<SID-CONC>` C1）

1. 完成 Turn 1 基线（`R903-BETA`）后发送裸 `"/compact"`，350ms 后发 `session/cancel`。
2. ACP 在 `361ms` 返回 `{"stopReason":"cancelled"}`，0 条 `session/update`。
3. Hook 序列：仅收到 1 条 `PreInvocation(initialNumSteps=3, lastUserInput="/compact")`，**未收到 `Stop` hook**（导致隔离 Hub 停留在 `state=running`，依赖 ACP 托管层在 `cancelled` 时补发 `Stop`）。
4. `transcript.jsonl`（3 行，**`checkpoints=0`**）：仅写入 `step=2 USER_INPUT("/compact")`，未写入 `CHECKPOINT`。
5. 随后发普通消息 `"取消后恢复检查..."`，`3.926s` 正常返回 `AFTER_CANCEL_OK`，Hub 恢复 `waiting_reply` 且 `compactions=0`。

### 3.8 危险/禁止路径：忙碌插话并发 `/compact` 与权限确认（`<SID-CONC>` C2 / C2b）

1. Turn A 启动 `echo R903_BUSY_CMD && sleep 4 && echo R903_BUSY_DONE`（`default` 模式触发 `session/request_permission`，测试客户端回 `allow_once` 放行）。
2. 在 `sleep 4` 运行约 1s 时并发发送 Turn B = `"/compact"`：
   - **Turn A 的 `session/prompt` 在 `3.114s` 被立刻 supersede 并返回 `stopReason="end_turn"`（此时 `sleep 4` 甚至还没结束！）**。
   - `sleep 4` 在第 4 秒完成后，Turn B 直接接管并写入 `step=9 CHECKPOINT`，随后以 `Stop(TERMINAL_CUSTOM_HOOK)` 结束（耗时 `8.357s`）。
   - **Turn A 原本要求的最终回复 `BUSY_A_OK` 被彻底截断丢失！**（Hub 时间线同样错抓了上上轮的 `AFTER_CANCEL_OK` 作为 Turn A 回复）。
3. 压后权限核查：纯单条 `echo R903_DENY_TEST` 被 `agy` 内置安全分类器自动放行（未发 `session/request_permission`）；随后的复合命令 `echo R903_BG_CMD && sleep 12 && echo R903_BG_FINISHED` **照常触发 `session/request_permission`**，确认压后安全确认机制未被关闭。

### 3.9 后台任务延续与常驻 `ks wait` 冲突（`<SID-CONC>` C3 / C4）

**A. 后台 shell 任务跨 `/compact`（C3）**
1. Turn 发起后台任务 `echo R903_BG_CMD && sleep 12 && echo R903_BG_FINISHED`（`WaitMsBeforeAsync=500`，任务 `task-16`），模型立刻回复 `BG_LAUNCHED`。
2. **关键现象**：虽然模型已回复 `BG_LAUNCHED`，但该轮的 `session/prompt` **并未返回**（在 5s 时仍阻塞），因为 ACP 要等到所有后台任务完成（`fullyIdle=true`）才结束 `session/prompt`。
3. 在第 5s 并发发送 `/compact`：前轮 `session/prompt` 立刻被 supersede 返回 `end_turn`；`/compact` 立刻写入 `step=19 CHECKPOINT`（且在 `# Running Background Tasks` 中保留 `task-16`），触发 `Stop(TERMINAL_CUSTOM_HOOK, fullyIdle=false)`——**但 `/compact` 自己的 `session/prompt` 同样保持阻塞**！
4. 第 12s `task-16` 完成：`PostToolUse` 触发、`step=20 SYSTEM_MESSAGE` 唤醒模型、模型在 `step=21` 输出完整后台任务结果、`Stop(NO_TOOL_CALL, fullyIdle=true)` 触发后，`/compact` 的 `session/prompt` 才在 `13.47s` 返回 `end_turn`。

**B. 常驻 `role="dev"` + `stopGuard` + 后台 `ks wait` 冲突（C4，及早期 `dev` 实测）**
1. 设 `role="dev"` 后，模型正常收尾被 `stopGuard` 拦截（`step=24`），按指示以 `WaitMsBeforeAsync=500` 在后台启动 `ks wait --timeout 25s`（`task-26`），回复后 `Stop` 触发 `fullyIdle=false`，隔离 Hub 进入 **`parked=true`**。
2. **已证实的核心冲突**：在 `parked=true`（`ks wait` 后台挂起）期间，ACP 的 **`session/prompt` 持续阻塞不返回**（`mp.inTurn` 永远为 `true`、`mp.prompts >= 1`；早期不设 `--timeout` 的 `dev` 用例中一直阻塞到 60s RPC 超时）。
3. 此时向 ACP 并发发 `/compact`：
   - 旧 `session/prompt` 被 supersede 返回 `end_turn`；
   - `step=29 CHECKPOINT` 写入成功并保留后台 `ks wait`（`task-26`）；
   - **但** `/compact` 的 `PreInvocation` 在 daemon 中被折叠为 `UserPromptSubmit`，清除了 `d.parkedWait[key]`，导致随后 `Stop` 触发一次 `stopGuard` 拦截（`step=30`）；
   - 隔离 Hub 下发留言与停下意图后，`ks wait` 照常醒来并在 `step=32` 投递留言，模型在 `step=33` 回复 `WAKE_AFTER_COMPACT_OK` 并正常退出，`/compact` 的 `session/prompt` 才在 `8.206s` 返回 `end_turn`。

---

## 四、支持矩阵

| 场景 / 组合 | 原生写入 `CHECKPOINT` | 多开模型轮次 | 可靠确认方式 | 压后可恢复/延续 | 首期纸鸢策略 |
|---|---|---|---|---|---|
| 托管 ACP + ≥1 轮回复 + 真正空闲 + 裸 `/compact` | **是**（实测） | **否**（实测） | `transcript.jsonl` 新 `SYSTEM/CHECKPOINT`（主）+ `Stop(TERMINAL_CUSTOM_HOOK)` 无 `PostInvocation`（辅） | **是**：同 `sessionId`、可收信、保留 `cwd`/`mode`/`MCP`/`role` | **可作为第一期受控启用候选**（需先等 R-902 合入并补齐最小改造） |
| 托管 ACP + ≥1 轮回复 + 带引导词 `/compact <text>` | 是（实测） | **是**（执行引导文） | 仅能靠 `transcript.jsonl` 新 `CHECKPOINT`（`Stop` 为普通 `NO_TOOL_CALL`） | 是，但存在自由文本当指令执行的风险 | **仅手动 / 首期不启用自动** |
| 空会话（0 轮回复）裸 `/compact` 或带词 `/compact` | **否**（直通模型） | 是（普通回答） | 无新 `CHECKPOINT`，`Stop(NO_TOOL_CALL)` | 未压缩 | **禁止自动触发**（前置门禁要求 ≥1 轮回复） |
| 普通文字提及 `/compact`（非开头） | **否**（对照通过） | 正常 1 轮 | 无新 `CHECKPOINT` | 正常 | 对照基线，无压缩 |
| 压缩中途 `session/cancel` | **否**（361ms 取消） | 否 | `stopReason="cancelled"`，0 `CHECKPOINT`，无 `Stop` hook | **是**（需 daemon 补发 `Stop` 防 Hub 卡 `running`） | **失败/取消路径**（释放暂停、不计数、不盲目重试） |
| 忙碌插话（`inTurn=true` 发 `/compact`） | 是，但**截断前轮** | 否（强停前轮） | 前轮被 supersede、工具完即 `TERMINAL_CUSTOM_HOOK` | **丢前轮收尾回复** | **严禁**（必须等主轮彻底空闲） |
| 存在后台 shell 任务时发 `/compact` | 是（保留后台任务并延续回调） | 后台完成时唤醒 | `CHECKPOINT` 已落盘，但 `session/prompt` 阻塞至后台任务全部结束 | 回调延续，但 RPC 语义与空闲态耦合 | **首期暂禁**（等待 `fullyIdle=true` 再压） |
| 常驻会话已挂后台 `ks wait` 时直接发 `/compact` | 是（保留 `ks wait` 并可唤醒） | 唤醒时续跑 | `session/prompt` 持续阻塞且 `PreInvocation` 清 `parkedWait` 引发 `stopGuard` 冲突 | 易与待命守卫、唤醒、RPC 超时冲突 | **首期禁止在已挂 `ks wait` 时强压**；必须用单次 `stopGuard` 豁免让主轮先 `fullyIdle` 结束再压 |
| 压后重连（`session/resume` / `session/load`） | 历史 `CHECKPOINT` 持久化保留 | 否 | `available_commands_update` 仍含 `compact`；`load` 不回放 `CHECKPOINT` | 可收信/调 MCP，但 **`mode` 与 `model` 均重置为默认** | **支持，但接回后必须同时重发 `session/set_mode` 与 `session/set_model`** |
| 存在活跃子任务（子代理回调延续） | **未测** | **未测** | 无实测证据 | 未知 | **保持禁用**（按验证边界禁止另派 Agent，未测项不开放） |
| 手开终端 `agy` / `agy -p` / `agy conversations compact` | 不在本次 ACP 托管通道范围 | — | — | — | **仅手动提示**，不抢占活跃会话 |

---

## 五、可靠完成判据（第一期接入硬性要求）

**严禁**将以下任一信号单独当作压缩成功：`available_commands_update` 含 `compact`、`session/prompt` 返回 `end_turn`、`PreInvocation` 见到 `/compact`、模型普通文本回复、`usage_update` / token 数值下降。

**可靠完成判据（裸 `/compact`）**：
1. **记录基线**：提交 `"/compact"` 前，在确认 `mp.prompts == 0 && !mp.inTurn && fullyIdle && activeSubagents == 0 && !ksWaitActive` 的同一临界区，读取目标会话 `transcript.jsonl` 当前最大 `CHECKPOINT` 步号 `baseCheckpointStep`（无则为 `-1`）与最大步号 `baseMaxStep`。
2. **发送纯文本裸命令**：通过同一 ACP 实例单独发送 `[{"type":"text","text":"/compact"}]`（首字符 `/`、不带附件/前缀/引导词）。
3. **落盘硬核验（主判据）**：在 `session/prompt` 返回 `stopReason == "end_turn"`（无 error、非 `cancelled`）后，复查同一 `sessionId` 的 `transcript.jsonl`，必须出现至少一条新记录满足：
   - `source == "SYSTEM"` 且 `type == "CHECKPOINT"` 且 `status == "DONE"`
   - `step_index > baseCheckpointStep` 且 `step_index > baseMaxStep`
   - `created_at` 不早于本次尝试起始时间（允许少量时钟缓冲，如 `-2s`）
4. **运行态辅证与异常兜底**：
   - 裸压缩预期无 `agent_message_chunk`、无 `PostInvocation`，且 `Stop` 的 `terminationReason == "TERMINAL_CUSTOM_HOOK"`。
   - 若返回 `cancelled`、RPC 报错、超时或 `transcript.jsonl` 未见符合条件的新 `CHECKPOINT`：一律记为 `cancelled` / `failed` / `unknown`，**不增加 `compactions` 计数、不重复盲发**，并立即解除消息投递暂停；若 `cancelled` 未触发 `Stop` hook，由托管层补发 `Stop` 避免 Hub 卡在 `running`。

---

## 六、未测项与原因

1. **子任务（Subagent）回调跨 `/compact` 延续性**：按本次 R-903 验证约束明确禁止另派 Agent，因此未启动真实子代理做跨压缩回调实验；第一期应对存在活跃子任务的会话保持禁用（推迟或拒绝 `session_compact`）。
2. **`--disable-slash-commands` 对 ACP 的影响**：实测 `agy acp --help`（1.6.0）无 `--disable-slash-commands` 参数（该参数仅位于 `agy --help` 打印模式）；未对其做额外实验。
3. **高上下文（300k+ token）压缩比与耗时上限**：按“少量无害短消息、节省额度”约束，本次仅验证协议语义、检查点落盘与恢复闭环，未构造 300k+ 长上下文；第一期上线前或首期灰度需另行观测长上下文的压缩耗时以校准执行超时阈值。

---

## 七、第一期最小接入建议（待 R-902 合入后实施）

1. **ACP 客户端保留命令与配置状态（`internal/relay/agy_acp.go`）**：
   - 在 `parseACPUpdate` 与 `ACPClient` 中保存 `available_commands_update`（记录 `hasCompactCommand` 及更新时间），在 `session/new`、`session/resume`、`session/load` 后同步刷新，供设备端计算 `supports_auto_compact`。
   - 重启接回（`recoverAgySession`）确保同时重发 `session/set_mode` 与原活跃模型的 `session/set_model`（本次实测两者在 `resume`/`load` 后都会重置为默认）。
2. **修复现有 `agy` 压缩检测与回复抓取（`internal/daemon/agy.go`）**：
   - 将“确认压缩成功”与“见到 `/compact` 前缀”解耦：不再仅靠 `strings.HasPrefix(checkSlash, "/compact")` 触发 `PreCompact`，改为以 `transcript.jsonl` 新增 `SYSTEM/CHECKPOINT`（归属到本实例且 `step_index` 递增）为准；并在裸 `/compact` 的 `Stop(TERMINAL_CUSTOM_HOOK)` 时即可核对 `CHECKPOINT` 立即记账，消除 1 轮延迟。
   - 修复 `agyReplyFromTail`：遇到 `SYSTEM/CHECKPOINT`（或最新 `USER_INPUT` 边界）即停止回溯，避免将上一轮回复张冠李戴为 `/compact` 轮次的回复。
3. **串行调度与单次 `stopGuard` 豁免（`internal/daemon/managed_sessions.go` + `resident.go`）**：
   - 仅开放受控的 `session_compact`（默认关闭、显式开启），强制只走**裸 `/compact`**。
   - Agent 申请并由 daemon 接手后，给该会话实例登记**单次 `stopGuard` 豁免**：本轮结束不强挂 `ks wait`，让主轮以 `fullyIdle=true` 且 `mp.prompts == 0` 干净收尾。
   - 在同一临界区复核空闲（`!inTurn && prompts == 0 && !ksWaitActive && activeSubagents == 0`）、暂停该会话普通消息投递并记录 `baseCheckpointStep`，再发送裸 `"/compact"`。
   - 核验新 `CHECKPOINT` 落盘后，通过正常 ACP 后续消息/恢复注入携带最新 `stateNote`、未决事项与排队消息（严格按消息 ID 去重，沿用 R-902 投递与回执约定），然后恢复正常收信或待命；若存在在跑 `ks wait` 或无法安全协调，直接拒绝/推迟并给手动操作建议。
