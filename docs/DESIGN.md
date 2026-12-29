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
   time. Paths are stored in canonical form (see *Aliases* below). Plans are
   persisted to the state dir and validated when loaded (known kinds, unique
   IDs, absolute paths); `plan apply` refuses plans older than 7 days and plans
   holding a command dscowboy never writes.
2. **Approve.** A human approves all, some (`1-3,7`), or none, on an interactive
   TTY. There is **no `--yes`**. A plan cannot be applied from a non-TTY.
   The LLM can *propose* plans; it can never approve or execute them. Keys typed
   before the prompt appears are discarded; Ctrl-C or EOF cancels. Every string
   on the approval screen is stripped of control and bidi characters, and
   shortened rows are repeated in full.
3. **Execute.** Each action is re-validated before running: path still exists,
   fingerprint unchanged, not a protected path, symlinks never followed
   (the link itself is acted on). A duplicate is trashed only while its kept
   copy still exists with the same size and is not the same file. Commands must
   match the built-in allowlist exactly. Failures are per-action, never fatal to
   the batch; actions that ran are marked done so re-applying a plan offers only
   the rest.
4. **Journal.** Every executed action is appended to the journal with enough
   information to undo it. `dscowboy undo` restores trashed items, never
   overwriting a file that has since taken their place.

### Action kinds

| Kind | Effect | Reversible |
|---|---|---|
| `trash` | Move to the OS trash (Recycle Bin / Trash / XDG Trash). Default for deletes. Refused on Windows removable drives, which have no Recycle Bin. | Yes (`dscowboy undo`, or the OS's own restore) |
| `delete` | Permanent removal. Only offered for regenerable caches where trashing makes no sense, and always labelled irreversible. | No |
| `clear` | Delete a cache or temp directory's *contents* (optionally only entries older than N days), keeping the directory itself. A folder counts as old only if nothing inside it is newer; sockets, pipes, links, other users' files and files in use are skipped. | No |
| `command` | Run a fixed, built-in cleanup command (e.g. `docker system prune -f`, `go clean -cache`). Argv comes from compiled-in detectors only — never from model output. | No |
| `empty-trash` | Empty the OS trash (per volume on Windows). | No |
| `compact-vdisk` | Compact a WSL or Docker Desktop `.vhdx` with `diskpart` (attach read-only, compact, detach). Windows only, needs an Administrator terminal, refused while the disk is in use; the disk is always detached afterwards. Nothing inside the disk changes. | Not needed |

### Protected paths

Never actionable regardless of plan source: filesystem roots, the home
directory itself, OS directories (`C:\Windows`, `C:\Program Files*`, `/System`,
`/usr`, `/bin`, `/etc`, …), the dscowboy state/config dirs, plus user-configured
`protected_paths`.

**Protected sets** (`config.ProtectSets`) are named groups of app data added to
the guard as labelled trees: `claude-sessions` (Claude Code transcripts,
checkpoints, prompt history) and `claude-scratchpad` (Claude Code's temp
folders). Both are on by default; `protect.<id>: false` in the config,
`--include <id>` for one run, or naming the set's detector (which shares its
ID, as in `clean claude-scratchpad`; never a category) switches one off.

Each set has an idle period (`ProtectSet.IdleDays`, `idle_days.<id>` in the
config, `--idle-days` per run): its detector offers only what has sat
untouched that long, as a `clear` whose `Depth` makes each unit go whole or
stay whole (`Depth: 2` on `<temp>/claude` is one folder per session). The age
rule is applied again when the plan runs. The temp cleanup lists Claude Code's
folders in its `Except`, so they follow the scratchpad's rule, not temp's
one day. While protected, a set's detector still measures it so `junk` and
`protect` can report what it holds (`Finding.Held`) and what is idle.

A protected tree *inside* a folder does not block a `clear` of that folder: the
size estimate and the executor both skip protected entries and descend into
directories that hold one (`Guard.Covered` / `Guard.Shelters`). Junk findings
that a protection covers entirely are reported separately as protected, never
offered. `trash`/`delete` of a path inside or containing a protected tree is
refused as before.

### Aliases

One folder can have many spellings: junctions and symlinked parents,
`C:\Documents and Settings`, 8.3 short names (`PROGRA~1`), letter case,
macOS `/var` → `/private/var`. The guard checks every path both as given and
as resolved by the OS (`GetFinalPathNameByHandle` on Windows, `EvalSymlinks`
elsewhere, which on Go 1.23+ no longer resolves Windows junctions). Protected
entries are stored in both forms too, including entries that don't exist yet.
The final element of a path is never resolved when it is itself a link, so
removing a link removes only the link.

### Privileges

dscowboy never self-elevates. When something needs admin/root (SMART data,
system caches, compacting virtual disks), it reports what was skipped and
prints the exact command to run elevated. `vdisks compact` checks whether it
is already running from an Administrator terminal and only then offers the
plan; a flag can't grant rights, and relaunching through UAC would move the
approval prompt into another window.

## 3. Capabilities

### Space analysis
- `volumes` — mounted volumes, usage bars, and a fill-up forecast from local history.
- `scan` — fast parallel directory scan, largest directories as a tree with bars.
- `top` — largest files. `types` — usage by file category/extension.
- `stale` — big files untouched for N days.
- Scan results are cached (`scan.cache_ttl`, counted from when the scan
  finished; `--fresh` to bypass), so repeat queries and chat tool calls are
  instant on big drives.
- Reading is held back on disks that need it. With no `scan.workers`, a scan
  of a spinning disk (`disk.SeekPenalty`) uses 2 readers at background I/O
  priority (`ioprio`: Windows background mode, Linux best-effort level 7;
  macOS has no cgo-free call). `--gentle` (or `scan.gentle`) uses 1 reader and
  sleeps after each folder as long as reading it took, so the disk is busy at
  most half the time; `--disk-use N` sets that share.
- Scans keep a per-folder record (`scan.State`): each folder's own size, file
  count, recent-write bytes and modification time (taken from the handle the
  folder is read through, since NTFS updates the copy in the parent's listing
  lazily), plus a read flag, and the running lists. Folders' results are
  recorded under a shared lock that a save takes exclusively, so a save never
  holds a folder half recorded. While a scan runs its state is saved every
  30 s (longer if saving is slow), and when it is stopped: by Ctrl-C (a
  `StoppedError`) or by `--time-limit`/`--max-files` (a partial result, never
  cached or snapshotted). The next run with the same options continues from
  it (`progress/`, kept 7 days). A complete scan leaves its state as a record
  (`records/`, kept 30 days); `--refresh` takes from it every folder that had
  no writes in the 30 days before the record and whose modification time is
  unchanged, with the record's largest and stale files inside, and reads the
  rest. Paths dscowboy's own plans changed (and undo restored) are logged in
  `records/changes.jsonl` and always read; a change without a path (a
  command) retires the records. A refresh misses changes deep inside such a
  folder and the per-type totals of reused folders, and says so.
- `grew` (and `scan --diff`, and the agent's `what_grew` tool) — every scan
  that actually runs saves a snapshot: the folder tree pruned to folders of
  1 MiB or more, at most 64 per parent and 12 levels deep, gzipped in the state
  dir. Snapshots are kept per root and per scan options (excludes and
  file-system crossing change sizes, so only like is compared with like): all
  from the last two days (up to 24), then one per day, for 90 days. A
  snapshot of a parent folder serves its subfolders. The diff counts growth
  and shrinking separately so one doesn't hide the other, reports new folders
  whole, descends into a folder only while a child explains the change, and
  lists the remainder as "files and small folders directly inside". A folder
  missing from the earlier snapshot under a pruned parent is shown as grown
  from under 1 MB, not as new.

### Cleanup & dedupe — the heart of the product
- `junk` — run detectors and report reclaimable space by category:
  temp files, OS trash, browser caches, package-manager caches (npm, yarn, pnpm,
  pip, uv, Go, Cargo, Gradle, Maven, NuGet, Homebrew, conda), dev artifacts
  (`node_modules`, Rust `target/`, `__pycache__`, …), Docker, Xcode, OS-specific
  caches and logs. Each finding has a safety tier: **safe** (regenerable) or
  **review** (look before you leap).
- `stray-caches` finds caches outside the places the other detectors know,
  from the folder names in saved scan records (`scan.State.Folders` walks a
  record without building its tree: 2.4M folders in about a second): a
  Hugging Face hub holds `models--*` folders with `blobs`, an Ollama store
  `blobs` and `manifests/registry.ollama.ai`, a uv cache `archive-v*` and
  `wheels-v*` with `CACHEDIR.TAG`, and so on. Each match is confirmed on disk
  and measured now; one another detector reports is left to it.
- `scratch-folders` clears the entries of folders declared in `scratch:` once
  untouched for their idle days, each entry whole (`plan.Clear` with depth 1,
  so ages are checked again when the plan runs). Drives, folders that hold
  the home folder, and protected folders can't be declared.
- `clean` — turn findings into a plan → approve → execute.
- `dupes` — duplicate finder: size bucket → partial hash (head+tail) → full
  SHA-256; hard links are not duplicates. `--plan` proposes trashing all but
  one copy per group, keeping per `--keep oldest|newest|shortest|path:<dir>`.
  `--link` instead plans `link` actions: each copy on the survivor's volume
  becomes a hard link to it. Groups with a copy changed in `--idle-days` (30)
  are left out, since a file still being written must not share its bytes.
  The executor checks both fingerprints, compares the two files byte for byte
  (the duplicate's own bytes are gone afterwards), links beside the copy and
  renames over it, so the path always holds a whole file. Not undoable, and
  the approval screen says the names then share every change.
- `trash <paths…>` — generic HITL removal.
- `vdisks` (Windows) — finds WSL distributions (from the `Lxss` registry key)
  and Docker Desktop disks, measures what running distributions use with `df`
  (stopped ones are never started just to measure), and prints the manual
  steps. `vdisks compact` plans `wsl --shutdown` plus one `compact-vdisk`
  action per disk. The `wsl-disks` junk detector reports disks over 1 GB as
  advice only.
- `undo`, `history`, `plan list|show|apply|rm`.

### Disk health
- `health` — SMART via `smartctl --json` when installed; OS-native fallback
  (Windows Storage reliability counters, macOS `diskutil`, Linux sysfs) for basic status.
  Serial numbers are never sent to cloud models. Each disk is mapped to its
  volumes (Windows `Get-Partition`, Linux `/proc/mounts`) and scored from 100
  (`health.Rate`): pending/reallocated sectors, media errors, wear,
  temperature, age, and its volumes' fullness and forecast, each with the
  points it cost. Space costs at most 45 points (grade D, never F alone); a
  drive reporting failure is capped at 10, a warning at 60.
- `doctor` — the checkup plus a junk report, turned into prescriptions:
  back up failing disks, `chkdsk /scan` (read-only) after media errors, and
  for each volume under pressure (95% full, 90% with under 100 GB free, or
  full within 30 days) its safe cleanups, the review-level ones, "Needs you"
  items worth at least 1 GB, and its biggest growth from saved snapshots.
  `doctor --plan` puts only the safe cleanups on pressured volumes into one
  plan for the usual approval; everything else stays a command to run.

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
internal/scan           parallel walker, summary model, cache, snapshots and diff
internal/junk           cleanup detectors (registry, per-OS)
internal/dupes          duplicate finder
internal/health         SMART / OS health probes
internal/plan           Plan/Action model, store, validation, executor, journal, undo
internal/vdisk          WSL / Docker Desktop virtual disk discovery and compaction (Windows)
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
Paths the model names always become `trash` actions; permanent deletes and
commands come only from detector findings. The tool result tells the model
what the human decided and what happened.

Tool results older than the last two user turns are trimmed so long chats stay
within the context window; Anthropic requests cache the conversation prefix.
Ollama requests set `num_ctx` (32k) so the system prompt is never silently
dropped, and a stream that ends without its final chunk is an error.

### Privacy (per provider)

`privacy: strict | standard | full` per provider. Defaults: cloud = `standard`,
`ollama` = `full` only when its host is loopback and the model is not a cloud
model; otherwise `standard`.

| Level | What the model sees |
|---|---|
| `full` | Real paths and metadata. |
| `standard` | Home directory → `~`, username masked as a whole word or path segment. |
| `strict` | Every path becomes an opaque handle like `@p12[.mp4]` or `@p7[node_modules]`, in tool output and in free text (errors, notes, the user's own messages); the agent maps handles back locally, also across streamed chunks. |

A conversation is never replayed to a different provider, or under a stricter
level than it was sent with: switching (or resuming a session that way) starts
a fresh conversation.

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
| State: plans, journal, sessions, volume history, scan snapshots | Windows `%LocalAppData%\dscowboy`, macOS `~/Library/Application Support/dscowboy`, Linux `$XDG_STATE_HOME/dscowboy` |
| Cache: scan cache | `os.UserCacheDir()/dscowboy` |

## 5. CLI conventions

- `--json` on every read command emits a stable machine schema; no persona text, no color.
- Exit codes: `0` ok · `1` error · `2` usage · `3` partial success · `4` plan declined.
- `NO_COLOR` respected; `--no-color` flag.

## 6. Non-goals (for now)

- Backups (see ROADMAP).
- Self-elevation.
- Sending file contents to any model.
- A full-screen TUI.
