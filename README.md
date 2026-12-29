<p align="center">
  <img src="docs/assets/hero.svg" alt="Disk Space Cowboy: find wasted space and get it back safely" width="100%">
</p>

<p align="center">
  <a href="https://github.com/bogware/disk-space-cowboy/actions/workflows/ci.yml"><img src="https://github.com/bogware/disk-space-cowboy/actions/workflows/ci.yml/badge.svg" alt="CI"></a>
  <a href="https://github.com/bogware/disk-space-cowboy/releases/latest"><img src="https://img.shields.io/github/v/release/bogware/disk-space-cowboy" alt="Latest release"></a>
  <a href="https://pkg.go.dev/github.com/bogware/disk-space-cowboy"><img src="https://pkg.go.dev/badge/github.com/bogware/disk-space-cowboy.svg" alt="Go Reference"></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-Apache%202.0-blue.svg" alt="License: Apache 2.0"></a>
  <img src="https://img.shields.io/badge/platforms-Windows%20%7C%20macOS%20%7C%20Linux-555" alt="Windows, macOS and Linux">
</p>

<p align="center">
  <a href="#install">Install</a> ·
  <a href="#quick-start">Quick start</a> ·
  <a href="#what-it-finds">What it finds</a> ·
  <a href="#safety-model">Safety model</a> ·
  <a href="#commands">Commands</a> ·
  <a href="#ai-doc-bytewell">AI</a> ·
  <a href="#configuration">Configuration</a>
</p>

---

**`dscowboy` finds the space your disks are wasting and helps you take it back without
breaking anything.** It tracks down duplicate files, caches, temp files, forgotten build
output, old installers and stale giants, tells you which are safe to clear, and clears
them only after you approve a plan. Files go to your OS trash by default, and
`dscowboy undo` brings them back.

Use it as a plain, deterministic command-line tool, or talk it over with **Doc Bytewell**,
a frontier sawbones of storage who looks over your disks and suggests what to clear.

<table>
  <tr>
    <td width="33%" valign="top">
      <h3>🔍 See where it went</h3>
      Drives with a fill-up forecast, a folder tree by size, the largest and stalest
      files, and what grew since last week.
    </td>
    <td width="33%" valign="top">
      <h3>🧹 Clear the junk</h3>
      Two dozen detectors for caches, temp files, package managers, Docker, ML models
      and build output, each rated <b>safe</b> or <b>review</b>.
    </td>
    <td width="33%" valign="top">
      <h3>🛡️ Nothing by surprise</h3>
      Every change is a plan you approve at a terminal, re-checked before it runs,
      journaled, and undoable from the trash.
    </td>
  </tr>
</table>

<p align="center">
  <img src="docs/assets/demo.svg" alt="Terminal output of dscowboy junk listing reclaimable caches totalling 88.8 GB" width="90%">
</p>

> [!NOTE]
> **Status: 0.6.** The safety model is stable and tested on Windows, macOS and Linux.
> Commands and output may still change before 1.0. Feedback and bug reports are welcome.

## Install

| Platform | Command |
|---|---|
| **macOS** (Homebrew) | `brew install --cask bogware/tap/dscowboy` |
| **Windows** (Scoop) | `scoop bucket add bogware https://github.com/bogware/scoop-bucket`<br>`scoop install bogware/dscowboy` |
| **From source** (Go) | `go install github.com/bogware/disk-space-cowboy/cmd/dscowboy@latest` |
| **Any platform** | Download an archive from [Releases](https://github.com/bogware/disk-space-cowboy/releases), check it against `checksums.txt`, and put `dscowboy` on your `PATH`. |

It's a single static binary with no runtime dependencies. On macOS, a binary downloaded
with a browser is quarantined because it isn't notarized; clear that with
`xattr -d com.apple.quarantine dscowboy` (Homebrew does this for you).

## Quick start

```sh
dscowboy                       # overview: your drives and where to start
dscowboy junk                  # what can be cleared, rated safe or review
dscowboy clean                 # plan, approve and clear the safe findings
dscowboy undo                  # changed your mind? restore what was trashed
```

Then dig deeper:

```sh
dscowboy scan ~ --depth 3                      # what's taking the space
dscowboy grew ~ --since 7d                     # what grew this week
dscowboy top ~ -n 30 --min-size 500MB          # the largest files
dscowboy top ~ --since 7d                      # the largest files written this week
dscowboy stale ~ --days 365                    # big files untouched for a year
dscowboy dupes ~/Pictures --plan --keep oldest # trash duplicate copies
dscowboy dupes ~/datasets --link               # keep every copy, store the bytes once
dscowboy scratch add ~/runs --idle-days 14     # old run folders become cleanable
dscowboy junk --root ~/code                    # node_modules, target/, .venv ...
dscowboy clean dev-artifacts --root ~/code --safe-only
dscowboy health                                # a 0-100 score per disk, with reasons
dscowboy doctor                                # what to fix first; --plan for the safe part
dscowboy scan ~ --refresh                      # reread only what changed since the last scan
dscowboy chat                                  # talk it over with Doc Bytewell
```

Run `dscowboy <command> --help` for every option.

## What it finds

| | What | How |
|---|---|---|
| 💽 | **Drives filling up** | `volumes` lists every drive with a fill-up forecast built from its history. |
| 📈 | **Sudden growth** | Every scan keeps a small record of folder sizes, so `grew` answers "my disk was fine last week, where did 40 GB go?" Before there's an earlier scan, it shows how the whole volume's usage changed and where the files written in the last week are. |
| 🗂️ | **Where the space went** | `scan` shows a folder tree, `top` the largest files, `types` usage by file type, and `stale` the big files nobody has touched in months. |
| 🧹 | **Junk** | Temp files, the OS trash, browser caches, package managers (npm, yarn, pnpm, pip, uv, Go, Cargo, Gradle, Maven, NuGet, Composer, Bun, Homebrew, Conda), Docker, Hugging Face and other ML caches, Xcode, GPU shader caches, crash dumps and old installers in Downloads. Hugging Face, Ollama, pip, uv, npm and PyTorch caches moved somewhere else (`HF_HOME`, `cache_dir=`, `OLLAMA_MODELS`) are found in your saved scans. |
| 🧪 | **Scratch folders** | Declare folders of rolling work (test runs, renders, experiments) with `scratch add`; entries untouched for their idle days are offered, each whole or not at all. |
| 🏗️ | **Build output** | With `--root`: `node_modules`, `target/`, `.venv`, `bin/` and `obj/`, Terraform providers and more in your project folders, each with how long its project has been idle. A recent `scan` is reused instead of walking the disk again. |
| 👯 | **Duplicates** | `dupes` matches by size, then a partial hash, then a full SHA-256, so files are only called duplicates when every byte matches. Hard links aren't counted twice, hashes are remembered between runs, and spinning disks are read one file at a time. `--link` keeps every copy and saves the space anyway, by making the copies hard links to one file. |
| 🐳 | **WSL and Docker disks** (Windows) | `vdisks` finds the `.vhdx` images that grow but never shrink. From an Administrator terminal, `vdisks compact` shrinks them after you approve. |
| 🩺 | **Failing disks** | `health` scores each disk from 0 to 100 with the reasons: SMART data through `smartctl` when it's installed, else what the OS reports (Windows Storage, `diskutil`, sysfs), plus how full its volumes are and how fast they're filling. `doctor` turns that into fixes, most urgent first. |
| 🐢 | **Big, slow drives** | Scans of spinning disks read with 2 readers at background I/O priority, so they don't monopolize the disk; `--gentle` and `--disk-use` hold back further. A stopped scan (Ctrl-C, `--time-limit`) continues where it left off, and `--refresh` rereads only folders that changed since the last complete scan. |

Sizes are what files really occupy on disk: sparse and compressed files count their
actual allocation, and hard links count once.

## Safety model

A tool that deletes files for a living has to earn trust. Every change, whether from
`clean`, `dupes --plan`, `trash` or the AI, goes through the same four steps.

<p align="center">
  <img src="docs/assets/safety.svg" alt="Plan, approve, execute, journal; dscowboy undo restores anything a plan trashed" width="100%">
</p>

1. **Plan.** A numbered list of concrete actions, each with a path, a measured size, the
   reason for it, and a fingerprint (size and modification time) taken when the plan
   was made.
2. **Approve.** You approve all, some (`1-3,7`) or none, at an interactive terminal.
   There is no `--yes` flag, and a plan can't be approved from a script. The AI can only
   *propose* plans; it can't approve or run them.
3. **Execute.** Each action is checked again just before it runs: the path must still
   exist, its fingerprint must be unchanged, and it must not be protected. Symlinks and
   junctions are never followed. A duplicate is trashed only while the copy being kept
   is still there. If one action fails the rest still run, progress is saved after each
   one, and re-applying the plan offers only what's left.
4. **Journal.** Everything that runs is logged. `dscowboy undo` restores trashed items
   (never over a file that has since taken their place), and `dscowboy history` shows
   the log.

| Action | Effect | Undo |
|---|---|:---:|
| `trash` | Move to the Recycle Bin, macOS Trash or XDG Trash. The default for your own files. | ✅ |
| `clear` | Empty a cache or temp folder's contents, keeping the folder. Files in use are skipped. | — |
| `delete` | Remove permanently. Used only for regenerable data, and marked `!` in the plan. | — |
| `command` | Run a tool's own cleanup, such as `docker system prune` or `npm cache clean`. The commands are built into dscowboy; a model can never supply one. | — |
| `empty-trash` | Empty the OS trash. | — |

<details>
<summary><b>The details that matter</b></summary>
<br>

- **Paths are checked in every spelling.** Junctions, symlinked folders, Windows short
  names (`PROGRA~1`) and `C:\Documents and Settings` all resolve to the real location
  before the protection check, so an alias can't reach a protected folder.
- **"Older than" means the whole folder.** An age-limited cleanup removes a folder only
  if nothing inside it is newer. Sockets, pipes, links and other users' files are
  skipped, so running sessions (tmux, ssh-agent, open apps) aren't broken.
- **The approval screen can't be spoofed.** Control and bidi characters in file names
  are shown escaped, shortened rows are printed in full, and text written by the AI is
  labelled as such. Keys typed before the prompt appears are discarded.
- **Saved plans are checked.** A plan file is validated when loaded, expires after
  7 days, and is refused if someone edited a command into it.
- **No elevation.** dscowboy never elevates itself. When something needs Administrator
  or root access, it tells you what was skipped and gives you the command to run.

</details>

<details>
<summary><b>Protected paths and sets</b></summary>
<br>

**Protected paths** are never touched, whatever a plan says: filesystem roots, your home
folder itself, OS and program folders, SSH and GPG keys, dscowboy's own state and
config, anything you add to `protected_paths`, and the protected sets below unless you
switch them off.

**Protected sets** are named groups of app data left alone by default. A cleanup that
contains one (such as your temp folder) clears around it, `junk` lists how much each
holds, and Doc can't propose changes to them. When you do clear one, only what has sat
untouched for its idle period goes, a whole Claude Code session folder or a whole
project's transcripts at a time, so sessions in use are never cut into.

| Set | Covers | Idle period | Default |
|---|---|---|---|
| `claude-sessions` | Claude Code transcripts, checkpoints and prompt history (`~/.claude/projects`, `file-history`, `sessions`, `history.jsonl`; honors `CLAUDE_CONFIG_DIR`) | 30 days | protected |
| `claude-scratchpad` | Claude Code's temp folders (`<temp>/claude`, `<temp>/claude-*`): session scratchpads, task output, extracted skills, screenshots | 5 days | protected |

```sh
dscowboy protect                              # sets, their size, and what's idle now
dscowboy clean claude-scratchpad              # clear the idle part once (you approve it)
dscowboy clean claude-scratchpad --idle-days 2
dscowboy clean --all --include claude-sessions  # let one cleanup include a set
dscowboy protect off claude-scratchpad        # let every cleanup include it
dscowboy config set idle_days.claude-scratchpad 3
```

Naming a set's detector is what lets it in: `clean temp` or `clean --all` never touch
a protected set.

</details>

<details>
<summary><b>Scripting and exit codes</b></summary>
<br>

In `--json` mode, or when no terminal is attached, a change command saves its plan and
prints it; apply it later with `dscowboy plan apply <id>`. When stderr isn't a terminal,
long commands print a progress line every 30 seconds.

| Code | Meaning |
|:---:|---|
| `0` | OK |
| `1` | Error |
| `2` | Usage error |
| `3` | Partial success |
| `4` | Declined, cancelled or needs approval |
| `130` | Interrupted |

</details>

## Commands

| | Command | What it does |
|---|---|---|
| **Find** | `volumes` | Volumes, usage and a fill-up forecast (built from history over time). |
| | `scan [path]` | Folder tree by size (`--depth`, `--top`, `--diff`). Every scan command takes `--refresh`, `--gentle`, `--disk-use`, `--time-limit` and `--max-files`. |
| | `grew [path]` | What grew or shrank since an earlier scan (`--since 7d`, `--min`); with none yet, recent writes and the volume's history. |
| | `top [path]` | Largest files (`-n`, `--min-size`, `--since 7d`). |
| | `types [path]` | Usage by category and extension. |
| | `stale [path]` | Big files not modified in N days (`--days`, `--min-size`). |
| | `junk [detector\|category...]` | Reclaimable junk (`--root`, `--under`, `--fresh`, `--list`, `--idle-days`). |
| | `dupes [path...]` | Duplicate files (`--min-size`, `--keep`, `--plan`, `--link`, `--fresh`). |
| | `vdisks [compact]` | WSL and Docker Desktop virtual disks, and compacting them (Windows). |
| | `health` | A score (A–F) per disk from SMART status, errors, wear, temperature, age and space. |
| | `doctor` | Checkup plus prescriptions, most urgent first (`--plan`, `--root`, `--dry-run`). |
| **Fix** | `clean [detector\|category...]` | Plan, approve and run a cleanup (`--all`, `--safe-only`, `--under`, `--trash`, `--dry-run`, `--idle-days`). |
| | `trash <path...>` | Move files to the OS trash after approval (`--permanent`). |
| | `plan list\|show\|apply\|rm` | Manage saved plans. |
| | `undo [plan-id]` | Restore what a plan moved to the trash. |
| | `history` | Everything dscowboy has changed. |
| **AI** | `chat` | Interactive chat (`--provider`, `--model`, `--resume`, `--sessions`). |
| | `ask "<question>"` | One-off question; Doc uses the same tools (`--show-prompt`). |
| | `--explain` | On `scan`, `grew`, `top`, `types`, `stale`, `junk`, `dupes`, `health`: adds commentary on the results. |
| **Setup** | `config show\|path\|set\|init` | Settings. |
| | `protect [on\|off <set>]` | What dscowboy never touches, such as Claude Code sessions, with sizes. |
| | `scratch [add\|rm <folder>]` | Folders of rolling work whose idle entries can go (`--idle-days`). |
| | `auth set\|remove\|status` | Store API keys in the OS keychain. |
| | `providers [test]` | Providers, models, privacy and credential status. |

**Global flags:** `--json` (machine-readable output; no prompts, no persona) ·
`--no-color` (`NO_COLOR` is also honored) · `--persona off|light|full` · `--config` ·
`--include <set>` (let one run touch a protected set).

## AI: Doc Bytewell

The AI features are **opt-in**. Nothing is sent anywhere unless you run `chat`, `ask` or
`--explain`.

```sh
dscowboy chat
dscowboy chat -p ollama -m qwen3:8b
dscowboy chat --resume          # continue the last session
dscowboy ask "why is my C: drive almost full?"
dscowboy junk --explain
```

In chat, Doc investigates with read-only tools: volumes, scans, largest files, file
types, stale files, junk, duplicates, disk health and plans. When he finds something
worth clearing, he proposes a plan, and you approve or decline it right there.
Slash commands: `/help` `/new` `/exit` · `/provider` `/model` · `/privacy` `/persona` ·
`/prompt` (shows exactly what was last sent) · `/usage` `/plans` `/undo` `/sessions`.

| Provider | Default model | Credentials |
|---|---|---|
| `anthropic` (default) | `claude-sonnet-5-5` | `ANTHROPIC_API_KEY`, `dscowboy auth set anthropic`, or an `ant auth login` profile |
| `openai` | `gpt-6.2-sol` | `OPENAI_API_KEY` or `dscowboy auth set openai` |
| `bedrock` | `anthropic.claude-sonnet-5-5` | Your AWS credentials (profile, environment, SSO or `AWS_BEARER_TOKEN_BEDROCK`) plus a region |
| `ollama` | `qwen3:8b` | None. Runs locally; honors `OLLAMA_HOST` |

Small local models are fine for `--explain`. For `chat` and `ask`, where Doc has to
choose and call tools, a larger model (roughly 14B and up) or a cloud provider gives
much more reliable answers. Whatever the model, it can only propose plans; you still
approve every change.

```sh
dscowboy providers                                  # what's configured
dscowboy providers test openai                      # send a tiny test prompt
dscowboy config set default_provider ollama
dscowboy config set providers.openai.model gpt-6.2-sol
dscowboy config set providers.bedrock.region us-east-1
```

API keys are read from environment variables first, then from your OS keychain (Windows
Credential Manager, macOS Keychain, or the Secret Service on Linux). They are never
written to the config file.

### Privacy

Each provider has a privacy level. Cloud providers default to `standard`. Ollama
defaults to `full` when it runs on this machine, and to `standard` for a remote host or
an Ollama cloud model.

| Level | What the model sees |
|---|---|
| `full` | Real paths and metadata. |
| `standard` | Your home folder appears as `~` and your username as `<user>`. |
| `strict` | Every path becomes an opaque handle like `@p12[.mp4]`, including paths in error messages and in what you type. Handles are mapped back to real paths only on your machine. |

At every level, **file contents are never read or sent**, and disk serial numbers are
never sent. Switching provider, or tightening privacy, mid-chat starts a fresh
conversation, so earlier messages are never re-sent somewhere new or with less
redaction. Use `/prompt` in chat or `ask --show-prompt` to check exactly what was sent.
Refusals and replies cut off at the token limit are reported plainly; dscowboy doesn't
silently retry on a different model.

## Configuration

`dscowboy config path` shows where everything lives, and `dscowboy config init` writes a
config file with the defaults filled in.

<details>
<summary><b>Example <code>config.yaml</code></b></summary>
<br>

```yaml
persona: light            # off | light | full
default_provider: anthropic
stale_days: 180
scan:
  exclude: [".git"]       # base names or full-path globs
  one_file_system: true   # don't cross into other mounts
  cache_ttl: 15m          # reuse scan results for this long
  gentle: false           # true: every scan as if run with --gentle
protected_paths:
  - ~/Archive
protect:                  # built-in sets; both default to true
  claude-sessions: true
  claude-scratchpad: true
idle_days:                # how long a set's items sit untouched before offered
  claude-sessions: 30
  claude-scratchpad: 5
scratch:                  # folders of rolling work (dscowboy scratch add)
  - path: E:\runs
    idle_days: 21         # 14 when not set
providers:
  anthropic: { model: claude-sonnet-5-5, privacy: standard }
  ollama:    { model: qwen3:8b, privacy: full, base_url: http://localhost:11434 }
```

</details>

| What | Default location | Override |
|---|---|---|
| Config | OS config folder, `dscowboy/config.yaml` | `DSCOWBOY_CONFIG` |
| State (plans, journal, chat sessions, volume history) | `%LocalAppData%\dscowboy`, `~/Library/Application Support/dscowboy`, or `$XDG_STATE_HOME/dscowboy` | `DSCOWBOY_STATE_DIR` |
| Cache (scan results, file hashes) | `%LocalAppData%\dscowboy\cache`, or the OS cache folder + `dscowboy` | `DSCOWBOY_CACHE_DIR` |

Chat sessions and plans stay on your machine.

## Development

```sh
go build ./...
go vet ./...
go test ./...
golangci-lint run ./...
```

CI runs the tests on Windows, macOS and Linux (with the race detector on macOS and
Linux), gofmt, golangci-lint and govulncheck, and cross-compiles for six targets. An
opt-in test exercises the real OS trash on Windows and macOS:
`DSCOWBOY_TEST_REAL_TRASH=1 go test ./internal/plan -run RealTrash`.

- Design notes: [docs/DESIGN.md](docs/DESIGN.md)
- What's next: [ROADMAP.md](ROADMAP.md)
- Contributing: [CONTRIBUTING.md](CONTRIBUTING.md)
- Security issues: report privately, as described in [SECURITY.md](SECURITY.md)
- Release notes: [CHANGELOG.md](CHANGELOG.md)

## License

[Apache 2.0](LICENSE)
