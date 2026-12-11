# Disk Space Cowboy

**Save time by saving space.**

`dscowboy` finds wasted space (duplicate files, caches, temp files, forgotten build
artifacts, old installers, stale giants) and helps you get it back safely. You can
use it as a plain, deterministic command-line tool, or chat with **Doc Bytewell**,
a frontier sawbones of storage who looks over your disks and suggests what to
clear.

Nothing is ever changed without your say-so. Every change starts as a plan, and you
approve it before anything runs. Files go to your OS trash by default, and
`dscowboy undo` brings them back.

```text
$ dscowboy junk
   SIZE  SAFETY  WHAT                    WHERE / NOTE
14.1 GB  safe    Temporary files         ~/AppData/Local/Temp · files in use are skipped
10.9 GB  safe    uv cache                ~/AppData/Local/uv/cache · re-downloaded on demand
10.8 GB  safe    Go build cache          ~/AppData/Local/go-build · rebuilt automatically
 6.1 GB  safe    pip cache               ~/AppData/Local/pip/Cache · wheels re-downloaded on demand
 5.7 GB  safe    npm cache               ~/AppData/Local/npm-cache/_cacache · re-downloaded on demand
 ...
Reclaimable: 88.8 GB  (package-cache 71.6 GB · temp 14.1 GB · system 4.3 GB · browser 917 MB)
```

## Features

- **See where the space went.** `volumes` lists your drives with a fill-up forecast.
  `scan` shows a folder tree, `top` the largest files, `types` usage by file type,
  and `stale` the big files nobody has touched in months.
- **Find junk.** Two dozen detectors cover temp files, the OS trash, browser
  caches, package managers (npm, yarn, pnpm, pip, uv, Go, Cargo, Gradle, Maven,
  NuGet, Composer, Bun, Homebrew, Conda), Docker, Hugging Face and other ML caches,
  Xcode, GPU shader caches, crash dumps and old installers in Downloads. With
  `--root`, they also find `node_modules`, `target/`, `.venv` and other build
  output in your project folders.
- **Find duplicates.** `dupes` groups files by size, then by a partial hash, then
  by a full SHA-256, so no two files are called duplicates unless their bytes
  match. Hard links aren't counted twice.
- **Fix it safely.** `clean`, `dupes --plan` and `trash` all follow the same
  plan → approve → execute flow, with a journal and `undo`.
- **Check disk health.** `health` reads SMART data through `smartctl` when it's
  installed, and falls back to what the OS can report (Windows Storage, `diskutil`,
  sysfs).
- **Ask the doctor (optional).** `chat`, `ask` and `--explain` use Anthropic, Amazon
  Bedrock, OpenAI or a local Ollama model. You choose what each provider is
  allowed to see.
- **Cross-platform.** Windows, macOS and Linux, as a single static binary.

## Install

Download a binary for your platform from
[Releases](https://github.com/bogware/disk-space-cowboy/releases) and put it on your
`PATH`. To build from source with Go installed:

```sh
go install github.com/bogware/disk-space-cowboy/cmd/dscowboy@latest
```

## Quick start

```sh
dscowboy                       # overview: volumes and where to start
dscowboy junk                  # find reclaimable junk
dscowboy junk --root ~/code    # ...including node_modules, target/, .venv
dscowboy clean                 # review and run a plan for the safe findings
dscowboy dupes ~/Pictures      # find duplicate files
dscowboy dupes ~/Pictures --plan --keep oldest
dscowboy scan ~ --depth 3      # what's taking the space
dscowboy top ~ -n 30 --min-size 500MB
dscowboy stale ~ --days 365
dscowboy health                # disk health
dscowboy undo                  # restore what the last plan trashed
dscowboy chat                  # talk it over with Doc Bytewell
```

Run `dscowboy <command> --help` for every option.

## Commands

| Group | Command | What it does |
|---|---|---|
| Find | `volumes` | Volumes, usage and a fill-up forecast (built from history over time). |
| | `scan [path]` | Folder tree by size (`--depth`, `--top`). |
| | `top [path]` | Largest files (`-n`, `--min-size`). |
| | `types [path]` | Usage by category and extension. |
| | `stale [path]` | Big files not modified in N days (`--days`, `--min-size`). |
| | `junk [detector\|category...]` | Reclaimable junk (`--root`, `--list`). |
| | `dupes [path...]` | Duplicate files (`--min-size`, `--keep`, `--plan`). |
| | `health` | SMART status, temperature, wear and errors. |
| Fix | `clean [detector\|category...]` | Plan, approve and run a cleanup (`--all`, `--trash`, `--dry-run`). |
| | `trash <path...>` | Move files to the OS trash after approval (`--permanent`). |
| | `plan list\|show\|apply\|rm` | Manage saved plans. |
| | `undo [plan-id]` | Restore what a plan moved to the trash. |
| | `history` | Everything dscowboy has changed. |
| AI | `chat` | Interactive chat (`--provider`, `--model`, `--resume`, `--sessions`). |
| | `ask "<question>"` | One-off question; Doc uses the same tools (`--show-prompt`). |
| | `--explain` | On `scan`, `top`, `types`, `stale`, `junk`, `dupes`, `health`: adds commentary on the results. |
| Setup | `config show\|path\|set\|init` | Settings. |
| | `protect [on\|off <set>]` | What dscowboy never touches, such as Claude Code sessions. |
| | `auth set\|remove\|status` | Store API keys in the OS keychain. |
| | `providers [test]` | Providers, models, privacy and credential status. |

Global flags: `--json` (machine-readable output; no prompts, no persona),
`--no-color` (`NO_COLOR` is also honored), `--persona off|light|full`, `--config`,
`--include <set>` (let one run touch a protected set).

## Safety model

1. **Plan.** Every change becomes a plan: a numbered list of concrete actions, each
   with a path, a measured size, the reason for it, and a fingerprint (size and
   modification time) taken when the plan was made.
2. **Approve.** You approve all, some (`1-3,7`) or none of the actions, at an
   interactive terminal. There is no `--yes` flag, and a plan can't be approved
   from a script. The AI can only *propose* plans; it can't approve or run them.
3. **Execute.** Each action is checked again just before it runs. The path must
   still exist, its fingerprint must be unchanged, and it must not be protected.
   Symlinks and junctions are never followed. If one action fails, the rest still
   run.
4. **Journal.** Everything that runs is logged. `dscowboy undo` restores trashed
   items, and `dscowboy history` shows the log.

| Action | Effect | Undo |
|---|---|---|
| `trash` | Move to the Recycle Bin, macOS Trash or XDG Trash. The default for your own files. | Yes |
| `clear` | Empty a cache or temp folder's contents, keeping the folder. Files in use are skipped. | No |
| `delete` | Remove permanently. Used only for regenerable data, and marked `!` in the plan. | No |
| `command` | Run a tool's own cleanup command, such as `docker system prune` or `npm cache clean`. The commands are built into dscowboy; a model can never supply one. | No |
| `empty-trash` | Empty the OS trash. | No |

**Protected paths** are never touched, whatever a plan says:

- filesystem roots
- your home folder itself
- OS and program folders
- SSH and GPG keys
- dscowboy's own state and config
- anything you add to `protected_paths`
- the protected sets below, unless you switch them off

**Protected sets** are named groups of app data that dscowboy leaves alone by
default. A cleanup that contains one (such as your temp folder) clears around it.
A plan that names one is refused, and Doc can't propose changes to it.

| Set | Covers | Default |
|---|---|---|
| `claude-sessions` | Claude Code transcripts, checkpoints and prompt history (`~/.claude/projects`, `file-history`, `sessions`, `history.jsonl`; honors `CLAUDE_CONFIG_DIR`) | protected |
| `claude-scratchpad` | Claude Code's temp folders (`<temp>/claude`, `<temp>/claude-*`): scratchpads, task output, extracted skills, screenshots | protected |

```sh
dscowboy protect                              # list sets and what they cover
dscowboy protect off claude-scratchpad        # from now on, temp cleanups include it
dscowboy clean --include claude-sessions      # one run only: offers transcripts of
                                              # projects with no session in 30 days
```

dscowboy never elevates itself. When something needs Administrator or root
access, it tells you what was skipped and gives you the command to run yourself.

**Exit codes:** `0` ok · `1` error · `2` usage · `3` partial success · `4` declined
or needs approval · `130` interrupted. In `--json` mode, or when no terminal is
attached, a change command saves its plan and prints it. You can apply the plan
later with `dscowboy plan apply <id>`.

## AI: Doc Bytewell

The AI features are opt-in. Nothing is sent anywhere unless you run `chat`, `ask` or
`--explain`.

```sh
dscowboy chat
dscowboy chat -p ollama -m qwen3:8b
dscowboy chat --resume          # continue the last session
dscowboy ask "why is my C: drive almost full?"
dscowboy junk --explain
```

In chat, Doc investigates with read-only tools: volumes, scans, largest files,
file types, stale files, junk, duplicates, disk health and plans. When he finds
something worth clearing, he proposes a plan, and you approve or decline it right
there. Slash commands:

- `/help`, `/new`, `/exit`
- `/provider`, `/model`
- `/privacy`, `/persona`
- `/prompt`: shows exactly what was last sent
- `/usage`, `/plans`, `/undo`, `/sessions`

### Providers

| Provider | Default model | Credentials |
|---|---|---|
| `anthropic` (default) | `claude-sonnet-5-5` | `ANTHROPIC_API_KEY`, `dscowboy auth set anthropic`, or an `ant auth login` profile |
| `openai` | `gpt-6.2-sol` | `OPENAI_API_KEY` or `dscowboy auth set openai` |
| `bedrock` | `anthropic.claude-sonnet-5-5` | Your AWS credentials (profile, environment, SSO or `AWS_BEARER_TOKEN_BEDROCK`) plus a region |
| `ollama` | `qwen3:8b` | None. Runs locally; honors `OLLAMA_HOST` |

```sh
dscowboy providers                                  # what's configured
dscowboy providers test openai                      # send a tiny test prompt
dscowboy config set default_provider ollama
dscowboy config set providers.openai.model gpt-6.2-sol
dscowboy config set providers.bedrock.region us-east-1
```

API keys are read from environment variables first, then from your OS keychain
(Windows Credential Manager, macOS Keychain, or the Secret Service on Linux). They are
never written to the config file.

### Privacy

Each provider has a privacy level. Cloud providers default to `standard`, and Ollama
defaults to `full`.

| Level | What the model sees |
|---|---|
| `full` | Real paths and metadata. |
| `standard` | Your home folder appears as `~` and your username as `<user>`. |
| `strict` | Every path becomes an opaque handle like `@p12[.mp4]`. Handles are mapped back to real paths only on your machine. |

At every level, file contents are never read or sent, and disk serial numbers are
never sent. Use `/prompt` in chat or `ask --show-prompt` to check exactly what was
sent. Refusals and replies cut off at the token limit are reported plainly; dscowboy
doesn't silently retry on a different model.

## Configuration

`dscowboy config path` shows where everything lives. `dscowboy config init` writes
a config file with the defaults filled in.

```yaml
persona: light            # off | light | full
default_provider: anthropic
stale_days: 180
scan:
  exclude: [".git"]       # base names or full-path globs
  one_file_system: true   # don't cross into other mounts
  cache_ttl: 15m          # reuse scan results for this long
protected_paths:
  - ~/Archive
protect:                  # built-in sets; both default to true
  claude-sessions: true
  claude-scratchpad: true
providers:
  anthropic: { model: claude-sonnet-5-5, privacy: standard }
  ollama:    { model: qwen3:8b, privacy: full, base_url: http://localhost:11434 }
```

| What | Default location | Override |
|---|---|---|
| Config | OS config folder, `dscowboy/config.yaml` | `DSCOWBOY_CONFIG` |
| State (plans, journal, chat sessions, volume history) | `%LocalAppData%\dscowboy`, `~/Library/Application Support/dscowboy`, or `$XDG_STATE_HOME/dscowboy` | `DSCOWBOY_STATE_DIR` |
| Cache (scan results) | `%LocalAppData%\dscowboy\cache`, or the OS cache folder + `dscowboy` | `DSCOWBOY_CACHE_DIR` |

Chat sessions and plans stay on your machine.

## Development

```sh
go build ./...
go vet ./...
go test ./...
```

For design notes, see [docs/DESIGN.md](docs/DESIGN.md). Plans for later releases
are in [ROADMAP.md](ROADMAP.md), and contribution guidelines in
[CONTRIBUTING.md](CONTRIBUTING.md). Please report security issues privately, as
described in [SECURITY.md](SECURITY.md).

## License

See [LICENSE](LICENSE).
