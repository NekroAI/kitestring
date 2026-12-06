# How Kitestring works

English · [中文](how-it-works.zh-CN.md)

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="assets/architecture-dark.svg">
  <img src="assets/architecture-light.svg" alt="Claude Code and Codex on each machine report to ks daemon through hooks and MCP; the daemons send events to ks hub and receive your decisions; you use the Hub's web app from any browser or phone.">
</picture>

## One binary, four roles

Everything is the same `ks` binary; the subcommand decides what it does.

| Command | Runs on | Does |
|---|---|---|
| `ks hub` | one always-on machine | receives events, derives each session's state, stores everything in SQLite, serves the web UI and API, sends notifications, writes summaries |
| `ks daemon` | every development machine | collects local hook events, buffers and replays them while offline, reads git state, caches decisions waiting to be injected |
| `ks hook <claude\|codex> <event>` | called by the agent | thin client to the daemon over a unix socket |
| `ks mcp` | started by the agent | the requirement and decision tools agents call |

The daemon connects **out** to the Hub over a WebSocket, so the Hub never needs to reach your machines — laptops behind NAT, on the road or asleep just reconnect and catch up.

## Where session state comes from

Session state is collected passively; agents don't have to report it.

- **Hooks.** `ks install` registers `ks hook` for Claude Code and Codex lifecycle events (session start and end, prompts, tool calls, permission requests, stop). Each hook forwards the event to the local daemon and returns immediately.
- **Session files.** The daemon reads the agents' local session files (read-only) for context usage and the latest activity.
- **Git.** For each session's working directory, the daemon reports the branch, worktree and number of dirty files. Sessions are grouped into projects by git remote, or by machine and path when there is no remote.

From these events the Hub derives the state you see on the workbench: running, waiting on you (a permission prompt or a question), standing by, finished, or lost.

**Hooks never get in your way.** `ks hook` has a 1.5-second hard timeout and lets the agent continue on any error — even when the daemon isn't running. It never exits with code 2, which agents would treat as "block".

## How decisions get back to the agent

1. An agent hits something you should decide and calls `decision_raise` with the options and its recommendation.
2. The decision shows up in your inbox, with a push notification to your phone or browser.
3. You answer on the workbench. The Hub routes the answer to the one session that asked and sends it to that machine's daemon.
4. The next time you send that session a message, its prompt hook injects the answer into the agent's context (`additionalContext`). If the session has ended, the answer is delivered when it resumes.

<p align="center"><img src="assets/screenshot-mobile-light.png" width="300" alt="A decision on a phone: the agent's question and recommendation, with mockups to choose from."></p>

Requirements work the same way: agents create and update them through MCP; you confirm drafts, hand them to a session, review and accept.

## Waiting for you (`ks wait`)

When an agent finishes a piece of work and needs your review or answer to continue, it can run `ks wait`. As soon as you answer, accept, send back, comment or hand it a new requirement in Kitestring, it wakes up with your input and carries on — no need to go back to the terminal. It's only for waiting on a person, never for timers or automatic continuation.

| | Claude Code | Codex |
|---|---|---|
| How it runs | background task: the turn ends normally, and Claude Code wakes the session when `ks wait` exits | foreground command: Codex can't wake on background exit, so the turn stays open until the command ends |
| Longest wait | 55 minutes, which is also the cap (the prompt cache is still warm on wake-up; a project setting can lower it, and a larger `--timeout` is clamped) | 30 minutes, which is also the default |
| Usage cost | none while waiting | Codex polls the command output, costing a little each time (mostly cache reads), hence the 30-minute cap |
| On timeout | ends quietly; continue in the conversation when you're back | tells the agent to wrap up — report progress and what it's waiting for, then end the turn; later answers arrive in the next conversation |

Waiting sessions show as "standing by" on the workbench, with how long they have waited and until when.

Resident sessions (manager / aide / developer) re-wait after a timeout. Once they have idled in a row (nothing to act on, no message from you) longer than the project's "go offline after idling" setting (4 hours by default), the next wake-up tells them to write a handoff and go offline instead of waiting again; the board marks them "handed off, offline". Messages addressed to them keep queuing; when you're back, run `ks takeover <role>` in the project directory to start a new session, which receives the handoff, the takeover overview and the queued messages.

## Agent tools

`ks mcp` is a local stdio MCP server that `ks install` registers for Claude Code and Codex. It finds out which session called it from its parent process, so agents don't pass session IDs.

| Tool | Purpose |
|---|---|
| `req_list` `req_get` | see the project's requirements |
| `req_create` | record a new requirement (as a draft until you confirm it) |
| `session_link_req` | mark that this session is working on a requirement |
| `req_update_status` | move a requirement along, e.g. to review |
| `evidence_attach` | attach test results, commits, screenshots or recordings for review |
| `decision_raise` | ask you to decide, with options, a recommendation and option images |
| `plan_create` `plan_update` `plan_get` `stage_submit` | split a large goal into stages, follow it, submit a finished stage |

The same operations are available on the command line (`ks req`, `ks plan`, `ks decision`, `ks wait`; see `ks --help`), which is handy when an agent's MCP connection is older than the installed `ks`.

## Account safety

The boundary follows each provider's own policy. What holds for all of them: Kitestring never modifies agent binaries, never reads, stores or forwards login credentials (`~/.claude`, `~/.codex`, `~/.gemini` or the keychain) and never proxies model traffic. AI summaries are optional and call only an OpenAI-compatible endpoint you configure separately, never a subscription.

### Claude Code

- Only officially documented extension points: hooks, `additionalContext`, MCP and read-only access to local session files.
- Nothing Kitestring does consumes your Claude subscription.
- Observe-only: Kitestring never starts sessions, sends prompts from the web, or automates `--resume` / tmux keystrokes. To switch to a fresh session, stop the old session (writing a handoff) and start a new one manually (`ks takeover <role>`).

### Codex

- Uses officially documented CLI automation (`codex exec`; documented support, not explicitly stated in provider terms).
- **Off by default** per device in **Settings → Devices**. While off, Kitestring only observes local session files and hooks without consuming quota.
- When you enable it on a device, Kitestring can start new sessions on that device under your own subscription. Guests, shares, and discussions can never trigger session creation. The project PM and aide can end sessions in their own project with `ks session stop` (MCP `session_stop`): sessions Kitestring started are ended directly by the daemon when idle or on standby, without waking them; running ones get a stop notice first, or are aborted immediately with `--force`; terminal sessions only get the stop notice, same as **Stop** on the dashboard; sessions Kitestring cannot start again (such as Claude Code) require `--confirm`. Who ended which session, when, and why is recorded on the session timeline and in the directive records on the Comms page.

### Antigravity

Integrated only in ways section 6 of Google's Antigravity terms permits: its credentials are never used outside the official runtime, the harness is never turned into a raw model proxy, and a subscription is never shared between people.

- **Interfaces**: the plugin (`hooks.json`, `mcp_config.json`, `rules/AGENTS.md`), MCP, ACP (`agy acp`), and the headless CLI.
- **Starting new sessions**: Kitestring separates session replacement into two explicit actions — stop the old session (writing a handoff) and start a new session (`ks session start` or the web UI, enabled by default per device and configurable in **Settings → Devices**). Guests, shares, and discussions can never trigger session creation.
- **Quota**: Kitestring-started sessions run under your own subscription and use your quota.
- **Permissions**: Dev sessions run in accept-edits / workspace mode so out-of-scope or high-risk operations go to your **Inbox** for your approval (never approved by guests or proxy); reviewer and advisor sessions run read-only. Dangerous operations are additionally constrained by instructions in `rules/AGENTS.md`. After upgrading Kitestring, re-run `ks install --agy` to refresh the plugin's copy; `ks status` tells you when it's needed.

The reasoning is recorded in D13 and D14 of [decisions.md](decisions.md).

## Data and security

- All local data lives in `~/.kitestring` (override with `KS_HOME`): the device token, the daemon socket and offline queue, logs and, on the Hub, the SQLite database and uploaded files.
- Each machine has its own device token, which you can revoke from **Settings → Devices**.
- The web UI uses a password (bcrypt, rate-limited sign-in) or passkeys, with an HttpOnly session cookie. If you expose the Hub to the internet, put it behind HTTPS.

## Further reading

Design documents are written in Chinese.

| Document | Contents |
|---|---|
| [requirements.md](requirements.md) | MVP requirements: positioning, architecture, views, data model, hook feasibility |
| [decisions.md](decisions.md) | Decision log and open questions |
| [hook-matrix.md](hook-matrix.md) | Tested Claude Code, Codex and Antigravity hook capabilities and state derivation rules |
| [landscape.md](landscape.md) | Survey of similar open-source projects |
| [naming.md](naming.md) | How the name was chosen |
