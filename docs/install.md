# Install Kitestring

> **0.x maintenance notice.** v0.10.5 is the final routine maintenance release for this series. Existing installations can keep running. On each machine, check the target with `ks update --check` before running `ks update`. Version 1.0 will require a separate installation. To pin this release, set `KS_VERSION` to `v0.10.5` for the installer. Back up the data directory, keys and external attachments before switching installations.

English · [中文](https://github.com/NekroAI/kitestring/blob/v0.10.5/docs/install.zh-CN.md)

Kitestring is a single binary, `ks`, for macOS, Linux and Windows (arm64 and x64; for Windows see [Windows](#windows)). One always-on machine runs the **Hub**; every machine where you run Claude Code, Codex or Antigravity runs the **daemon**.

## 1. Install `ks`

```sh
curl -fsSL https://raw.githubusercontent.com/NekroAI/kitestring/v0.10.5/scripts/install.sh | sh && export PATH="$HOME/.local/bin:$PATH"
```

The script picks the right build for your system, verifies it against `SHA256SUMS.txt`, installs it to `~/.local/bin/ks`, and adds the install directory to your shell profile (`~/.zshrc`, `~/.bash_profile` / `~/.bashrc`, `~/.config/fish/config.fish` or `~/.profile`) if it is not already on `PATH`. Set `KS_VERSION=v0.1.0` to pin a version, `KS_INSTALL_DIR` to change the directory, or `KS_NO_MODIFY_PATH=1` to skip editing shell profiles. To update later, use `ks update` (see [Updating](#updating)).

Prefer to do it by hand? Download `kitestring-<version>-<darwin|linux>-<arm64|amd64>.tar.gz` below, check it against `SHA256SUMS.txt`, and put `ks` somewhere stable — `ks install` writes the binary's absolute path into your agent configuration, so don't move it afterwards.

## 2. Hub (one always-on machine)

```sh
ks hub passwd                                              # set the web login password
ks install --hub   # run the Hub as a service on 0.0.0.0:7310
```

Open `http://<hub address>:7310` in a browser and sign in. To reach the Hub from outside your network, put it behind a reverse proxy with HTTPS or forward the port yourself.

### Attachment directory

Attachments, prototype bundles and thumbnails live in `~/.kitestring/files` next to the database by default. If the system disk is short on space you can keep them on another disk (for example an always-attached external drive); the database stays where it is:

```sh
mkdir -p /Volumes/DataSSD/kitestring-files                     # the directory must exist
ks install --hub \
  --hub-files-dir /Volumes/DataSSD/kitestring-files            # passed to the service as --files-dir
```

You can also run `ks hub serve --files-dir <dir>` directly, or set `KS_FILES_DIR` (`--files-dir` wins). When you re-run `ks install --hub` later without `--hub-files-dir`, it keeps the directory configured in the installed service instead of going back to the default; to go back to the default, pass `--hub-files-dir default` (write `./default` for a directory literally named default).

Slow log: the Hub writes requests and database operations slower than a threshold (500ms by default) to hub.log (`请求慢` with path, duration and connection-pool waits; `数据库操作慢` with the statement and call site). Change it with `ks hub serve --slow 1s` or `KS_SLOW`; `0` turns it off.

- The directory must already exist; the Hub never creates it, because creating it under an unmounted drive's mount point would silently write to the system disk.
- If the directory is missing, not writable, blocked by macOS privacy protection, or the check gets no answer within 5 seconds (usually macOS waiting on a permission prompt), the Hub still starts but rejects uploads, logs the reason, and **Settings → Account → Attachment storage** shows "storage unavailable" with the reason and how to grant access. While unavailable it re-checks every 30 seconds and before every upload, so remounting the drive or granting access needs no restart.
- Attachments uploaded before the change can stay in `~/.kitestring/files` and remain viewable (read-only; new files go only to the new directory). To move them, see "Moving attachments and deployment backups to another disk" below.
- **Settings → Account → Attachment storage** shows the current location and how much space is used.
- **Attachments are not part of deployment backups**: `scripts/deploy.sh` backs up only the binary and the database. Back up the attachment directory (default or custom) yourself.

### The Hub launcher (macOS)

On macOS the Hub service runs through a small, fixed launcher: `~/.kitestring/bin/ks-launcher` (`$KS_HOME/bin/ks-launcher` when `KS_HOME` is set). It only starts the `ks hub serve …` command after it, forwards stop signals, and returns the same exit code (source in `cmd/ks-launcher`).

- **Why**: when the attachment directory is on an external drive, macOS requires the background service to be granted access; without it, file operations hang waiting for a system prompt. `ks` is ad-hoc signed, so macOS identifies it by its contents, and every upgrade or deploy that replaces `ks` loses the grant. A launcher that never changes keeps the grant, and every new `ks` started under it inherits it, so you grant access once.
- **Installation**: `ks install --hub` installs it if it is missing (from the `ks-launcher` next to `ks`, shipped in the macOS release archive; `scripts/deploy.sh` installs it when deploying from source) and writes the service command as `<ks-launcher> <ks> hub serve …`. Only the Hub uses it: only the Hub reads and writes the attachment directory, and the daemon service is unchanged.
- **Granting access**: the first access to the external drive shows a prompt; allow it. Or add `~/.kitestring/bin/ks-launcher` up front under **System Settings → Privacy & Security → Full Disk Access** (press ⌘⇧G in the file picker to type the path) and turn it on, or allow ks-launcher to access "Removable Volumes" under **Files and Folders**. Until then **Settings → Account → Attachment storage** shows "storage unavailable" with these steps; it recovers on its own once access is granted.
- **Never replace it**: `ks install` and `scripts/deploy.sh` install it only when it is missing and never replace an existing one (if it differs from a fresh build they only print a note). Do not overwrite it by hand; `ks uninstall` leaves it in place too.
- **Deploying from source needs the dedicated signing keychain first**: before the first `scripts/deploy.sh`, run `scripts/codesign-init.sh` once. It creates a dedicated signing keychain (`~/Library/Keychains/kitestring-signing.keychain-db`) with a random password stored in the login keychain (generic password, silently readable by `/usr/bin/security`), imports a local self-signed code signing certificate "Kitestring Local Signing", and sets its key partition list (`apple-tool:,apple:,codesign:`) so `codesign` never pops up a keychain dialog (reused if already initialized; no password is asked for; if the login keychain is locked it explains why and exits, so log in at this Mac's desktop and run it again). Every deploy then silently fetches the password, unlocks the dedicated keychain, signs `ks` with `--keychain` (identifier `ai.nekro.kitestring`), and immediately locks it back. If the dedicated keychain, certificate, or password entry is missing the deploy fails before building, and if signing fails it stops before replacing anything; it never falls back to an ad-hoc signature. If an older certificate exists in the login keychain, running `scripts/codesign-init.sh` migrates to the dedicated keychain (because the new certificate has a new identity, macOS will ask once more for external-drive access after the first deploy; pass `--reset` to recreate the dedicated keychain). Note on security trade-off: allowing `/usr/bin/security` to read the dedicated keychain password without prompting means any process running as your macOS user can also read it and sign with this local self-signed certificate; that is an intentional, acceptable trade-off for a local-only signing certificate.
- **If it is deleted or replaced**: re-running `ks install --hub` (or a deploy) installs a new one, which has to be granted access again as above; remove the old entry in System Settings.
- **Deploying from inside a daemon-managed session (macOS)**: sessions spawned by `ks daemon` (`agy acp` / `codex`) run inside the `ai.nekro.kitestring.daemon` launchd job, where a synchronous `launchctl bootout` would terminate the caller before `bootstrap` runs. Both `scripts/deploy.sh` and `ks update` detect when they are running inside the daemon service (`KS_MANAGED_BY_DAEMON=1` or an ancestor PID matching the daemon) and automatically hand off to a detached one-shot launchd job so `bootout`, `bootstrap`, verification, and rollback finish cleanly; the latest log is kept at `~/.kitestring/logs/deploy-last.log`.

To switch a machine whose Hub service is already registered: after deploying (or upgrading), run `ks install --hub` once. The attachment directory configured before is kept. Then grant access as above.

### Moving attachments and deployment backups to another disk

`scripts/deploy.sh` keeps deployment backups (old binary, database, DSH plugin copy) in `~/.kitestring/backups` by default. To use another directory, set `KS_BACKUP_DIR`, or write the path on the first line of `~/.kitestring/backup-dir` (used by every later deploy). The directory must already exist and be writable; if the drive is not mounted, the deploy fails before building, changes nothing, and never falls back to the default directory. The latest 10 backups are kept (`KS_KEEP_BACKUPS`), and rollback reads the old binary from this directory.

Move existing attachments and backups with `scripts/migrate-storage.sh`: it copies everything, checks the file count and every file's sha256, and writes a record to `~/.kitestring/migrations/`. It suggests the next step only when the check passes, and deleting the old copy is a separate step that needs explicit confirmation. Every step supports `--dry-run`. With an external drive at `/Volumes/DataSSD`:

```sh
mkdir /Volumes/DataSSD/kitestring                                        # the parent must exist
scripts/migrate-storage.sh copy ~/.kitestring/files   /Volumes/DataSSD/kitestring/files
scripts/migrate-storage.sh copy ~/.kitestring/backups /Volumes/DataSSD/kitestring/backups
# once both say the check passed, switch the configuration
ks install --hub --hub-files-dir /Volumes/DataSSD/kitestring/files
echo /Volumes/DataSSD/kitestring/backups > ~/.kitestring/backup-dir
# check Settings → Account → Attachment storage and open a few old and new attachments; copy again to pick up files added meanwhile
scripts/migrate-storage.sh copy ~/.kitestring/files /Volumes/DataSSD/kitestring/files
scripts/migrate-storage.sh delete-old ~/.kitestring/files   /Volumes/DataSSD/kitestring/files   --confirm-delete-old
scripts/migrate-storage.sh delete-old ~/.kitestring/backups /Volumes/DataSSD/kitestring/backups --confirm-delete-old
```

`verify` checks without copying. The check passes when every file in the old directory exists in the new one with the same sha256; extra files in the new directory (attachments uploaded after the switch) are counted but do not fail the check.

## 3. Every development machine

In the web UI, open **Settings → Devices** and click **Add device**. The setup guide that opens gives the full commands for your platform and tools; the token is shown only this once. A device that has never connected is listed as waiting to connect, with a button that reopens the guide (without the token). The same steps:

**1. Install `ks`** (installs to `~/.local/bin` and adds it to your shell profile automatically; the trailing `export` makes `ks` available in the current terminal right away):

```sh
curl -fsSL https://raw.githubusercontent.com/NekroAI/kitestring/v0.10.5/scripts/install.sh | sh && export PATH="$HOME/.local/bin:$PATH"
```

Minimal Linux installs may lack curl; install it first (e.g. `sudo apt update && sudo apt install -y curl`).

**2. Log in to the Hub** with an address other machines can reach — not `127.0.0.1` or `localhost`:

```sh
ks login --hub http://<hub address>:7310 --token kst_xxx
```

**3. Hook up your tools and start the background service:**

```sh
ks install                    # all device components (Claude Code, Codex, Antigravity, daemon)
ks install agy                # Antigravity only (same as ks install --agy)
ks install claude daemon      # Claude Code + daemon only
ks install codex daemon       # Codex + daemon only
```

`ks install` writes the hooks and MCP server (backing up every file first; `--dry-run` previews, `ks uninstall` undoes) and registers the daemon as a service: launchd on macOS (starts at login), a systemd user service on Linux. Hooking up Claude Code needs `claude` on your PATH.

On a Linux server, to start at boot and keep running after you log out:

```sh
sudo loginctl enable-linger "$USER"
```

Without systemd (a Docker container, for example) `ks install` reports that `systemctl` is missing; the hooks and MCP server are still written. Start the daemon by hand — it won't start at boot:

```sh
nohup ks daemon >> ~/.kitestring/daemon.log 2>&1 &
```

**4. Codex only:** open codex, run `/hooks` and trust every hook starting with `ks hook codex`. Untrusted hooks don't run, so Codex sessions won't show up.

**5. Check:**

```sh
ks status
```

`"connected": true` means you're connected; the device turns **online** in the web device list, with its hostname, platform and version. Start a Claude Code, Codex or Antigravity session and it shows up within seconds.

- Can't reach `daemon.sock`: the daemon isn't running — go back to step 3 (in a container, use the `nohup` line).
- `"connected": false`: wrong Hub address or token. Logs: `~/.kitestring/logs/daemon.log` on macOS, `journalctl --user -u kitestring-daemon -n 50` on Linux.

For DSH, see [DeepSeek Harness (DSH)](#deepseek-harness-dsh) below.

## Windows

Windows 10 1809 or later and Windows 11 (x64 / arm64) are supported. Both the Hub and the daemon run on Windows; if Windows is your only computer, install both on it. Run everything below in PowerShell; no administrator rights are needed.

**1. Install `ks`**:

```powershell
irm https://raw.githubusercontent.com/NekroAI/kitestring/v0.10.5/scripts/install.ps1 | iex
```

It installs `~\.local\bin\ks.exe` and adds that folder to your user PATH (new terminals pick it up). `$env:KS_VERSION` and `$env:KS_INSTALL_DIR` work as on macOS / Linux. To install by hand, download `kitestring-<version>-windows-<amd64|arm64>.zip` and put `ks.exe` somewhere permanent.

**2. One computer: Hub and daemon together**

```powershell
ks hub passwd
ks install --hub   # run the Hub as a service
```

Open `http://127.0.0.1:7310`, sign in, and add this computer under Settings → Devices; follow the Windows commands in the guide (`ks login --hub http://127.0.0.1:7310 --token …`, then `ks install`). To use your phone, allow ks through Windows Firewall when it asks on the Hub's first start (Private networks for your LAN), then open `http://<your computer's LAN address>:7310` on the phone.

**3. Services**: `ks install` registers a per-user Task Scheduler task, `Kitestring daemon` (`Kitestring hub` for the Hub). It runs in the background after you sign in to Windows, without a window, and restarts a minute after it exits. To keep it from starting at sign-in:

```powershell
ks install --autostart=false    # register only; start it with schtasks /run /tn "Kitestring daemon"
```

Logs are in `~\.kitestring\logs\daemon.log` (`hub.log` for the Hub). `ks uninstall` removes the tasks and the config it wrote.

**4. Claude Code, Codex, Antigravity, and DSH**: Claude Code on Windows runs hooks with Git Bash or PowerShell; `ks install` writes them so `ks.exe` is started directly, which works with either. For Codex, trust the `ks hook codex` entries in `/hooks` as on other systems. DeepSeek Harness (DSH) desktop and web profiles are supported on Windows too: launch DeepSeek Harness once to initialize its profile, run `ks install dsh`, and restart the desktop app (`ks daemon` serves a loopback-only HTTP bridge with a per-user bearer token file `$KS_HOME/daemon.http.json` for Node.js plugins on Windows).

## Multiple Claude configs

If you start Claude Code with different config directories (for example a shell function that exports `CLAUDE_CONFIG_DIR`), hook up each directory explicitly. Kitestring does not discover them on its own.

```sh
claude-x() ( export CLAUDE_CONFIG_DIR="$HOME/.claude-x"; export ANTHROPIC_BASE_URL=…; export ANTHROPIC_API_KEY=…; command claude "$@" )

ks install --claude-dir ~/.claude-x --launcher claude-x   # --launcher is optional; repeat the pair for more directories
ks install --status                                        # per directory: hooks, MCP, permission, and what is missing compared with ~/.claude
ks uninstall --claude-dir ~/.claude-x                      # remove this directory only; plain `ks uninstall` removes all
```

- The directory list is kept in `~/.kitestring/claude-dirs.json`; re-running `ks install` (or upgrading) updates `~/.claude` and every listed directory. A `CLAUDE_CONFIG_DIR` set in the current shell is hooked up too. `--dry-run` lists the changes per directory.
- Each directory gets the hooks, the `mcp__kitestring` permission and the user-scope MCP registration (`claude mcp add` runs with that `CLAUDE_CONFIG_DIR`).
- Sessions from a non-default directory show a small tag with the directory name (without the leading dot, e.g. `claude-x`) and "Claude Code · claude-x" in the session details. The default `~/.claude` shows nothing extra.
- "Copy resume command" gives `<launcher> --resume <id>` when a launcher is set, otherwise `CLAUDE_CONFIG_DIR=<dir> claude --resume <id>` (the directory must already hold a login).
- Credentials stay out: only the directory path and name are reported. `ANTHROPIC_API_KEY` and `ANTHROPIC_BASE_URL` are never read, stored or logged.

What is shared and what is separate: the Hub, the session list, requirement and decision data, and the role prompts (delivered by the Hub) are the same for every directory. Each config directory has its own user-level `CLAUDE.md`, project memory, custom agents, skills and login. `ks install --status` lists what `~/.claude` has that the directory lacks. To share personal preferences, symlink them yourself, e.g. `ln -s ~/.claude/CLAUDE.md ~/.claude-x/CLAUDE.md` (Kitestring never creates links for you).

## DeepSeek Harness (DSH)

DSH sessions join the board through the bundled Host plugin (`dsh-plugin/`), supported on macOS, Linux, and Windows (`desktop` and `web` profiles). It uses DSH's own session events and `agent.followup()` / `steer()`, so no `ks wait` process is involved: the plugin keeps a `/wait` request open between turns and wakes the same agent when you answer in Kitestring (a running turn receives the message at its next step).

**Quick setup on any machine (macOS / Linux / Windows)**:

1. Ensure `ks` is installed and `ks status` reports `"connected": true`, and open DeepSeek Harness Desktop once (or run `dsh --profile web` once) so its profile directory is initialized.
2. Run a single command (the plugin is embedded inside the `ks` binary — no source checkout needed):

```sh
ks install dsh                         # extracts the bundled plugin to $KS_HOME/dsh-plugin and links all initialized desktop / web profiles
ks install dsh --dsh-profile desktop   # target a specific profile only
ks install --status                    # check DSH plugin status across profiles
ks uninstall dsh                       # remove the plugin and patch entries
```

3. Restart DeepSeek Harness Desktop for changes to take effect (`web` profile reloads automatically within a few seconds). When `ks` is upgraded via `ks update` or `scripts/deploy.sh`, `ks daemon` refreshes the managed `$KS_HOME/dsh-plugin` copy automatically on startup.

For plugin development, `scripts/install-dsh-plugin.sh --profile web --dev` still symlinks the repo's `dsh-plugin/` directory directly (symlinks are never overwritten by `ks install dsh` or upgrades).

Sessions then appear with the DSH mark. `ks role …` works inside DSH shells (the plugin injects `DSH_KITESTRING_SESSION`, the root session, which also holds inside subagents and when DSH was started from a Claude Code terminal); do not run `ks wait` there — the daemon answers it immediately and explains that the plugin owns standby. On Windows, `ks daemon` also serves a loopback-only `127.0.0.1` HTTP bridge protected by a per-user bearer token file (`$KS_HOME/daemon.http.json`) because Node.js on Windows cannot connect to Go `AF_UNIX` `daemon.sock` files; the plugin reloads it automatically whenever the daemon restarts.

The plugin reports token usage and context size (the session ring), and ends every session it hosted when the Host process disappears. Creating or resuming DSH sessions from Kitestring, and two-way native approval, are not implemented yet.

## Handoff

When compacting or switching sessions, hand off: click "Hand off" on a session in the web UI so the old session writes a structured handoff, then run `ks takeover <role>` in the project directory (for example `ks takeover pm`; `--tool codex` or `--tool agy` starts it in Codex or Antigravity, `--print` only prints the command). If the old session's MCP lacks `handoff_write`, it can use `ks handoff --doing … --next …` instead. See [roles.md](roles.md) for the full flow.

## Updating

Run `ks update`: it downloads the latest stable 0.x release, verifies it against `SHA256SUMS.txt`, replaces `ks` and restarts the Hub and daemon services (launchd / systemd / Task Scheduler) that run this `ks`. `ks update --check` only reports whether a newer version exists. Development builds from source are left alone unless you pass `--force`.

Versions 0.2.0 and earlier have no `ks update`: re-run the install script, then restart the services: on macOS run `ks install` again; on Linux run `systemctl --user restart kitestring-daemon` (and `kitestring-hub` on the Hub machine).

All local data lives in `~/.kitestring` (override with `KS_HOME`) and is kept across updates.

## Build from source

```sh
# Requires Go 1.27+, Node 22+, pnpm
cd web && pnpm install && pnpm build && cd ..
make build        # output: bin/ks, with the web UI embedded
```
