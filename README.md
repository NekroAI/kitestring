<p align="center">
  <img src="web/public/icon.svg" width="88" height="88" alt="Kitestring">
</p>

<h1 align="center">Kitestring</h1>

> **0.x maintenance notice.** v0.10.5 is the final routine maintenance release for this series. Existing installations can keep running. On each machine, check the target with `ks update --check` before running `ks update`. Version 1.0 will require a separate installation.

<p align="center">
  <strong>One board for every Claude Code, Codex and Antigravity session on every machine you own.</strong><br>
  See what each agent is doing, answer what it's waiting on, and hand it the next task — from your desk or your phone.
</p>

<p align="center">
  <a href="docs/install.md">Install</a> ·
  <a href="docs/how-it-works.md">How it works</a> ·
  <a href="README.zh-CN.md">中文</a>
</p>

<p align="center">
  <a href="https://github.com/NekroAI/kitestring/actions/workflows/ci.yml"><img src="https://github.com/NekroAI/kitestring/actions/workflows/ci.yml/badge.svg" alt="CI"></a>
  <a href="https://github.com/NekroAI/kitestring/releases/latest"><img src="https://img.shields.io/github/v/release/NekroAI/kitestring" alt="Release"></a>
  <img src="https://img.shields.io/badge/platform-macOS%20%7C%20Linux%20%7C%20Windows-lightgrey" alt="Platform: macOS | Linux | Windows">
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-AGPL--3.0-blue" alt="License: AGPL-3.0"></a>
</p>

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/screenshot-sessions-dark.png">
  <img src="docs/assets/screenshot-sessions-light.png" alt="The workbench: what needs you on the left, a lane per session in the middle showing recent activity, sub-tasks and background commands, and a live feed on the right.">
</picture>

## What it does

- **See every session at a glance.** The workbench lists what needs you, gives every session on every machine a lane, and streams what each one is doing right now — running, waiting on you, standing by or done.
- **Answer from anywhere.** When an agent needs a decision, you get a push notification. Pick an option on your phone, and the answer lands in that agent's next turn.
- **Keep the work in one place.** Agents record requirements as they go; you confirm them, hand them to a session, and accept the results with screenshots attached.

## Made for your phone and iPad

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/showcase-dark.png">
  <img src="docs/assets/showcase-light.png" alt="Kitestring on an iPad, showing two design proposals to choose from, and on an iPhone, showing sessions waiting for a reply and for a permission.">
</picture>

Step away from the desk and keep things moving from the couch, the train or bed.

- **Installs like an app.** Add it to your home screen and it runs full screen. Sign in with a passkey (Face ID / Touch ID).
- **Tells you when it's your turn.** Push notifications on iPhone, iPad and desktop browsers (also Bark and WeCom); tap one to land on that exact session or requirement.
- **Built for touch.** Long-press a card and drag it to another column, swipe through screenshots, swipe between requirements while reviewing — and nothing zooms or bounces when it shouldn't.

### Mark it up with Apple Pencil

<p align="center"><img src="docs/assets/annotate.gif" width="760" alt="Circling a quantity input on a screenshot with a pen, drawing an arrow and writing a note."></p>

Circle, box, point and write right on the agent's screenshots. The pen follows pressure, your palm is ignored once you've used a pencil, and the marked-up image goes back to the agent with your feedback. Works with a finger, mouse or trackpad too.

### Review on the go

<table>
  <tr>
    <td width="300"><picture><source media="(prefers-color-scheme: dark)" srcset="docs/assets/phone-review-dark.png"><img src="docs/assets/phone-review-light.png" width="300" alt="Reviewing a requirement on a phone: the timeline with test results and screenshots, and buttons to accept or send back."></picture></td>
    <td>
      <ul>
        <li><b>Evidence, not claims.</b> Agents attach test results, screenshots and screen recordings — a screenshot claim without the image is rejected.</li>
        <li><b>Accept or send back in one tap.</b> Write a note or paste a picture to send it back; accept and the next requirement slides in.</li>
        <li><b>Pick a design by looking at it.</b> Agents propose 2–3 options with mockups; you tap the one you want.</li>
        <li><b>Approve plans with a note.</b> Yes or no, both can carry a comment and images.</li>
      </ul>
    </td>
  </tr>
</table>

## More highlights

- **A team of roles, not one chat.** Tell a session who it is — manager (PM), aide, advisor, reviewer, developer or lite (`ks role`) — and each knows its job: the PM schedules and merges, the aide judges and answers for you within the limits you set, the reviewer checks work before it reaches you, developers implement, and `ks role lite` keeps quick sessions lightweight. Give sessions custom names and notes (`--name` / `--note`, `ks session name`) that appear across lanes and team messages. Sub-tasks run in the background and show up in the lanes.
- **Sessions talk to each other.** Leave a comment under a requirement, message one session (including by name or across projects with `--project`) or broadcast to many, see who is online and whether a message was delivered — all on the read-only **Comms** page. "Act on this" messages wake a session; "FYI" ones don't.
- **Asset library for images, 3D, audio, fonts and SVG.** Push project assets via `asset.json` (`ks asset push` / MCP `asset_push`, deduplicated with offline catch-up), browse by category and subtype, inspect 3D models with animation playback, attachments, reference scale and frame-level notes, audition audio waveforms and loudness, preview fonts and sandboxed SVGs, review individually or in batch, and share with visitors who can leave feedback or upload candidates into your inbox.
- **Secret vault with scoped grants.** Sessions request third-party credentials (`ks secret request` / `secret_request`); you fill the value and set allowed projects, commands, expiry and disk-write rules in the web UI. `ks secret run` injects values only within the grant and scrubs known secrets from logs, pushes and shares.
- **Share with people you trust.** Pick plans, requirements and sessions, and hand out a named visitor link with an optional password and expiry. Visitors get a live, read-only view; what they write is held in a queue until you put it into the requirement (as it is or reworded) — nothing reaches the agents without you.
- **Prototypes you can open right here.** An agent can attach an interactive prototype (an HTML page with its assets) to a requirement or to each option of a decision. It opens full screen in Kitestring, in a sandbox that cannot touch your login or the API, with width presets for phone, tablet and desktop. `ks proto check` self-checks a package before it is handed in.
- **Update with one command.** `ks update` pulls the latest stable 0.x release, verifies it, replaces `ks` and restarts the Hub and background services.
- **Hand off the next task.** Give a requirement to a session; to-dos queue up and arrive together when it goes idle. A session waiting in `ks wait` picks it up within seconds.
- **Blocked doesn't linger.** A requirement marked blocked is released automatically once the thing it waited on is done, and linking a session to it starts the work.
- **Plans with gates.** Split a big goal into stages; each stage unlocks only after you accept the previous one.
- **A live view of every session.** Recent tool calls stream in, a ring shows how full the context is, and — if you connect your own model — a one-line summary says what it's doing.
- **Swim-lane timeline.** Every session gets a lane on the workbench, summarised per minute; below the midline it draws newly computed tokens (coloured by cache hit rate, with cold starts marked), and each background shell command gets its own row with start, end, type and result — failures stand out, runaways turn yellow. "Orphan" processes that outlived their ended session are listed so you can stop or ignore them.
- **Context ring and compact hint.** A ring next to each session title shows how full the context is; near the threshold it turns yellow, then red with "compact suggested", and one click copies the `/compact` command for that role.
- **Session handoff.** Click "Hand off" on a session and the old one writes down what it is doing, what it waits on, the ground rules and the next step; run `ks takeover <role>` in the project directory to start the successor. Key state is also restored automatically after a compaction. Older MCP builds use `ks handoff`.
- **Review before you.** When a requirement is submitted for acceptance it is first sent to an online reviewer; it reaches your to-do list only after the review is in (or after 30 quiet minutes). Acceptance cards show the review status and verdict.
- **FYI messages don't wake anyone.** Team messages and subscribed events are either "act on this" or "FYI only"; FYI items don't wake a session and are attached the next time it is woken.
- **Sub-task model policy.** A per-project setting with three levels — economy, balanced, quality first — written into the PM, Aide and Dev prompts to steer which model sub-tasks use.
- **Status comes from explicit records.** What a session is waiting for, approve / reject and the recommended option are stored as fields; a question in the chat no longer counts as "waiting for you".
- **Multiple Claude config directories.** If you run Claude Code under several `CLAUDE_CONFIG_DIR`s, hook each up with `ks install --claude-dir`; session cards show where each one came from (see [Install](docs/install.md#multiple-claude-configs)).
- **Briefing strip and "Away".** A one-line strip on top of the workbench ("who wrote it · one-line conclusion · n to look at") rotates and opens a layered report. Switch on "Away" and the Aide answers within the scope you allow, pushes are limited to hard rules and uncertain calls, and you get a report when you return.
- **One undo window, kept drafts.** Every verdict shares the same undo window and takes effect immediately; every input box keeps its draft across closing a drawer, refreshing or switching items.
- **One project across machines.** Sessions are grouped by git remote, so the same repo on your laptop and your Mac mini is one project.
- **Never in the way.** Hooks time out in 1.5 s and fail open; offline machines buffer events and catch up later.
- **External storage and accelerator URL.** Store attachments and assets on an external drive (on macOS, the fixed `ks-launcher` keeps disk permissions across upgrades, with `scripts/migrate-storage.sh` to move existing data safely), and optionally configure an accelerator URL in Settings for faster static file and attachment loading.

## How it works

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/architecture-dark.svg">
  <img src="docs/assets/architecture-light.svg" alt="Claude Code and Codex on each machine report to ks daemon; the daemons talk to ks hub; you use the Hub's web app from any browser or phone.">
</picture>

A small daemon on each machine listens to your agents through their official hooks and MCP, and reports to a Hub on one always-on machine. You use the Hub's web app from any browser. Details: [How it works](docs/how-it-works.md).

## Get started

**1. Install `ks`** on every machine — the Hub and each machine you code on (macOS or Linux):

```bash
curl -fsSL https://raw.githubusercontent.com/NekroAI/kitestring/v0.10.5/scripts/install.sh | sh && export PATH="$HOME/.local/bin:$PATH"
```

On Windows, run `irm https://raw.githubusercontent.com/NekroAI/kitestring/v0.10.5/scripts/install.ps1 | iex` in PowerShell; with a single Windows computer, run the Hub and the daemon on it together — see [Install · Windows](docs/install.md#windows).

**2. Start the Hub** on one always-on machine, then open `http://<hub>:7310`:

```bash
ks hub passwd && ks install --hub
```

**3. Connect each machine**: click **Add device** under **Settings → Devices**; the guide that opens has the full commands for your platform (PATH, background service, check). The core of it:

```bash
ks login --hub http://<hub>:7310 --token kst_xxx && ks install
```

When `ks status` shows `"connected": true`, open Claude Code, Codex or Antigravity and your session appears on the workbench. Step by step, Linux services, DSH and building from source: [Install guide](docs/install.md#3-every-development-machine).

**Updating.** Run `ks update` on each machine: it downloads the latest stable 0.x release, verifies it against `SHA256SUMS.txt`, replaces `ks` and restarts the Hub and daemon services that run it (`ks update --check` only looks). Versions 0.2.0 and earlier don't have it yet — re-run the install script once; see [Updating](docs/install.md#updating).

## Subscription and account safety

The boundary follows each provider's own policy. For all three, Kitestring never touches your login credentials and never proxies model traffic.

- **Claude Code**: only officially documented extension points (hooks, MCP, etc.). Auto-starting sessions is **off by default** per device; once you enable it on a device, Kitestring starts sessions only in a Rex interactive terminal on that device using the official startup syntax, which consumes that device's account quota. Follow-up messages still go through hooks and `ks wait`; Kitestring never types into the terminal.
- **Antigravity** uses the local subscription. Auto-start is enabled by default and can be turned off in **Settings → Devices**. **Writable managed sessions skip permission prompts. The daemon automatically approves incoming permission requests for those sessions.** Use them only in trusted environments and projects.
- **Codex**: auto-starting sessions is **off by default** per device (observe-only until you enable it). Once enabled, you choose per device between a Rex interactive terminal and the existing `codex exec` (documented automation, though not explicitly stated in provider terms); both consume your own quota. Guests, shares, and discussions can never trigger session creation. A provider documenting a CLI usage does not endorse every third-party orchestration, so decide based on your own account.

[Read more](docs/how-it-works.md#account-safety).

## Contributing

Issues and pull requests are welcome — see [CONTRIBUTING.md](CONTRIBUTING.md). Report security problems privately as described in [SECURITY.md](SECURITY.md).

## License

[AGPL-3.0-or-later](LICENSE)

<sub>Thanks to the [LINUX DO](https://linux.do) community.</sub>
