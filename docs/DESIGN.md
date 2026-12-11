# Disk Space Cowboy — Design

> **North star: save you time by saving you space.**
>
> Disk Space Cowboy finds wasted space — duplicates, junk, temp files, caches,
> forgotten build artifacts, stale giants — explains it, and helps you fix it
> safely. Every feature should shorten the path from "my disk is full" to
> "problem solved, nothing important lost".

## 1. Product shape

One binary, `dscowboy`, two faces:

| Mode | Invocation | Nature |
|---|---|---|
| CLI | `dscowboy <command>` | Deterministic, scriptable, `--json` everywhere, no network unless asked. |
| Chat | `dscowboy chat` | Inline terminal REPL with **Doc Bytewell**, a frontier sawbones of storage, backed by a pluggable LLM. |

Inference is **opt-in**: `dscowboy ask "..."`, the `--explain` flag on analysis
commands, and `chat`. Nothing calls a model unless you ask it to.

### Personas

`persona: off | light | full` (config, `--persona` flag). Controls flavor text in
human CLI output and the chat system prompt. JSON output never carries persona
text. Technical facts (paths, sizes, commands) are always exact and unadorned.

## 2. Safety model (HITL)

All mutations follow **Plan → Approve → Execute → Journal**.

1. **Plan.** Any destructive intent — from a CLI command or from the AI agent —
   becomes a `Plan`: a list of concrete `Action`s with path, measured size,
   reason, reversibility, and a fingerprint (size + mtime) captured at planning
   time. Plans are persisted to the state dir.
2. **Approve.** A human approves all, some (`1-3,7`), or none, on an interactive
   TTY. There is **no `--yes`**. A plan cannot be applied from a non-TTY.
   The LLM can *propose* plans; it can never approve or execute them.
3. **Execute.** Each action is re-validated before running: path still exists,
   fingerprint unchanged, not a protected path, symlinks never followed
   (the link itself is acted on). Failures are per-action, never fatal to the batch.
4. **Journal.** Every executed action is appended to the journal with enough
   information to undo it. `dscowboy undo` restores trashed items.

### Action kinds

| Kind | Effect | Reversible |
|---|---|---|
| `trash` | Move to the OS trash (Recycle Bin / Trash / XDG Trash). Default for deletes. | Yes (`dscowboy undo`, or the OS's own restore) |
| `delete` | Permanent removal. Only offered for regenerable caches where trashing makes no sense, and always labelled irreversible. | No |
| `clear` | Delete a cache or temp directory's *contents* (optionally only entries older than N days), keeping the directory itself. Files in use are skipped. | No |
| `command` | Run a fixed, built-in cleanup command (e.g. `docker system prune -f`, `go clean -cache`). Argv comes from compiled-in detectors only — never from model output. | No |
| `empty-trash` | Empty the OS trash (per volume on Windows). | No |

### Protected paths

Never actionable regardless of plan source: filesystem roots, the home
directory itself, OS directories (`C:\Windows`, `C:\Program Files*`, `/System`,
`/usr`, `/bin`, `/etc`, …), the dscowboy state/config dirs, plus user-configured
`protected_paths`.

**Protected sets** (`config.ProtectSets`) are named groups of app data added to
the guard as labelled trees: `claude-sessions` (Claude Code transcripts,
checkpoints, prompt history) and `claude-scratchpad` (Claude Code's temp
folders). Both are on by default; `protect.<id>: false` in the config or
`--include <id>` for one run switches one off.

A protected tree *inside* a folder does not block a `clear` of that folder: the
size estimate and the executor both skip protected entries and descend into
directories that hold one (`Guard.Covered` / `Guard.Shelters`). Junk findings
that a protection covers entirely are reported separately as protected, never
offered. `trash`/`delete` of a path inside or containing a protected tree is
refused as before.

### Privileges

dscowboy never self-elevates. When something needs admin/root (SMART data,
system caches), it reports what was skipped and prints the exact command to
run elevated.

## 3. Capabilities (v1)

### Space analysis
- `volumes` — mounted volumes, usage bars, and a fill-up forecast from local history.
- `scan` — fast parallel directory scan, largest directories as a tree with bars.
- `top` — largest files. `types` — usage by file category/extension.
- `stale` — big files untouched for N days.
- Scan results are cached (`scan.cache_ttl`, `--fresh` to bypass), so repeat
  queries and chat tool calls are instant on big drives.

### Cleanup & dedupe — the heart of the product
- `junk` — run detectors and report reclaimable space by category:
  temp files, OS trash, browser caches, package-manager caches (npm, yarn, pnpm,
  pip, uv, Go, Cargo, Gradle, Maven, NuGet, Homebrew, conda), dev artifacts
  (`node_modules`, Rust `target/`, `__pycache__`, …), Docker, Xcode, OS-specific
  caches and logs. Each finding has a safety tier: **safe** (regenerable) or
  **review** (look before you leap).
- `clean` — turn findings into a plan → approve → execute.
- `dupes` — duplicate finder: size bucket → partial hash (head+tail) → full
  SHA-256; hard links are not duplicates. `--plan` proposes trashing all but
  one copy per group, keeping per `--keep oldest|newest|shortest|path:<dir>`.
- `trash <paths…>` — generic HITL removal.
- `undo`, `history`, `plan list|show|apply|rm`.

### Disk health
- `health` — SMART via `smartctl --json` when installed; OS-native fallback
  (Windows Storage reliability counters, macOS `diskutil`, Linux sysfs) for basic status.
  Serial numbers are never sent to cloud models.

### AI
- `ask "question"` — one-shot agent turn with tools.
- `--explain` on analysis commands — deterministic output, then a model's take.
- `chat` — the full REPL. Sessions are saved locally (`chat --resume`).

## 4. Architecture

```
cmd/dscowboy            main package
internal/cli            cobra commands, output rendering, approval prompts
internal/config         config file, paths (config/state/cache dirs)
internal/secrets        env + OS keychain lookup
internal/ui             styling, human sizes, bars, tables, persona lines
internal/volumes        volume listing + usage history/forecast
internal/scan           parallel walker, summary model, cache
internal/junk           cleanup detectors (registry, per-OS)
internal/dupes          duplicate finder
internal/health         SMART / OS health probes
internal/plan           Plan/Action model, store, validation, executor, journal, undo
internal/trash          OS trash implementations (windows / darwin / xdg)
internal/llm            provider-neutral chat types + adapters:
                          anthropic (1P + Bedrock Mantle), openai (Responses), ollama
internal/agent          agent loop, tool registry, privacy redaction, system prompt
internal/chat           inline REPL, slash commands, sessions
```

### LLM layer

A single `llm.Provider` interface: one streaming `Chat` call taking system prompt,
messages, and tool specs; returns the assistant message, stop reason, and usage.
Adapters translate to native SDK types. Provider-native assistant payloads (e.g.
Anthropic thinking blocks) are kept on the message and replayed verbatim to the same
provider; switching provider falls back to the neutral representation.

| Provider | SDK | Default model | Auth |
|---|---|---|---|
| `anthropic` | `anthropic-sdk-go/v2` | `claude-sonnet-5-5` | `ANTHROPIC_API_KEY` / keychain / `ant auth login` profile |
| `bedrock` | `anthropic-sdk-go/v2/bedrock` (Mantle) | `anthropic.claude-sonnet-5-5` | AWS credential chain, `AWS_BEARER_TOKEN_BEDROCK` |
| `openai` | `openai-go` (Responses API) | `gpt-6.2-sol` | `OPENAI_API_KEY` / keychain |
| `ollama` | native `/api/chat` over HTTP | `qwen3:8b` | none (local) |

### Agent

Manual tool-use loop (needed for HITL gating). Read-only tools run freely:
`list_volumes`, `scan_directory`, `largest_files`, `file_types`, `stale_files`,
`find_junk`, `find_duplicates`, `disk_health`, `list_plans`.
One mutating tool, `propose_plan`, which **builds a Plan from paths or junk
finding IDs, measures sizes itself, and hands it to the human approval gate**.
The tool result tells the model what the human decided and what happened.

### Privacy (per provider)

`privacy: strict | standard | full` per provider. Defaults: cloud = `standard`,
`ollama` = `full`.

| Level | What the model sees |
|---|---|
| `full` | Real paths and metadata. |
| `standard` | Home directory → `~`, username masked anywhere it appears. |
| `strict` | Every path becomes an opaque handle like `@p12[.mp4]` or `@p7[node_modules]`; the agent maps handles back locally. |

File *contents* are never sent at any level. Device serial numbers are never sent
to cloud providers. `/prompt` in chat and `--show-prompt` on `ask` print exactly
what was sent.

### Secrets

Env vars first, then the OS keychain (`dscowboy auth set <provider>`). Keys are
never written to the config file or logs.

### Files on disk

| Purpose | Location |
|---|---|
| Config | `os.UserConfigDir()/dscowboy/config.yaml` (`DSCOWBOY_CONFIG` overrides) |
| State: plans, journal, sessions, volume history | Windows `%LocalAppData%\dscowboy`, macOS `~/Library/Application Support/dscowboy`, Linux `$XDG_STATE_HOME/dscowboy` |
| Cache: scan cache | `os.UserCacheDir()/dscowboy` |

## 5. CLI conventions

- `--json` on every read command emits a stable machine schema; no persona text, no color.
- Exit codes: `0` ok · `1` error · `2` usage · `3` partial success · `4` plan declined.
- `NO_COLOR` respected; `--no-color` flag.

## 6. Non-goals (v1)

- Backups (see ROADMAP).
- Self-elevation.
- Sending file contents to any model.
- A full-screen TUI.
