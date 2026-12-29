# Changelog

All notable changes are documented here. This project follows
[Semantic Versioning](https://semver.org/).

## [Unreleased]

### Added
- Caches moved out of their usual places are found: Hugging Face, Ollama,
  pip, uv, npm and PyTorch caches under `HF_HOME`, `cache_dir=`,
  `OLLAMA_MODELS` and the like, from the folder names saved scans recorded
  (`stray-caches`). On one 6 TB drive that found 130 GB in six caches
  nothing reported before.
- `dscowboy scratch add <folder>` declares a folder of rolling work (test
  runs, renders, experiments); entries untouched for its idle days (14 unless
  set) are offered by `junk` and `clean scratch-folders`, each whole.
- `dupes --link` keeps every copy and still saves the space: copies on the
  same drive become hard links to one file. Groups with a copy changed in the
  last 30 days (`--idle-days`) are left out, and each pair is compared byte
  for byte just before linking.
- Doc can rate the disks and ask the doctor: `disk_health` returns scores,
  grades and reasons, and a new `doctor` tool returns the prescriptions.
- `doctor` examines every disk and prescribes fixes, most urgent first:
  back up a failing disk, free space on volumes that are nearly full or
  filling fast, review what grew. `doctor --plan` puts the safe cleanups on
  those volumes into one plan for approval; the rest are commands to run.
- `health` scores each disk from 0 to 100 (A to F) and lists what cost each
  point: SMART status, pending and reallocated sectors, read errors, wear,
  temperature, age, and how full its volumes are and how fast they fill.
- Stopped scans continue where they left off. Progress is saved while a scan
  runs and when Ctrl-C stops it; running the same command again picks it up
  (`--fresh` starts over). `--time-limit` and `--max-files` stop a scan early
  with a partial result, marked as such.
- `--refresh` on every scan command rereads only folders that changed since
  the last complete scan, from a per-folder record each complete scan saves.
  On a 5.1 TB drive with 2.4M folders it took 1 minute instead of 5 1/2.
  Paths dscowboy itself changed are always reread.
- Scans of spinning disks use 2 readers at background I/O priority instead
  of 2 per CPU core: 24 readers kept a 6 TB drive 100% busy with a queue of
  29, slowing everything else on it. `--gentle` (or `scan.gentle: true`)
  uses 1 reader and keeps the disk idle half the time; `--disk-use N` sets
  the share.
- The scan progress line shows roughly how far along it is.
- `junk` and `protect` show how much each protected set holds and how much of
  it is idle, with the command that clears the idle part. The Claude Code
  scratchpad could reach 100 GB without being mentioned.
- A `claude-scratchpad` detector clears Claude Code session folders untouched
  for 5 days, each folder whole or not at all; sessions in use are kept, and
  the age is checked again when the plan runs. The temp cleanup leaves those
  folders to it. Before, including the set cleared nothing while any session
  was active.
- Naming a protected set's detector, as in `clean claude-scratchpad` or
  `clean claude-sessions`, includes the set for that run. Categories and
  `--all` still leave protected sets alone.
- `idle_days.<set>` in the config and `--idle-days` on `junk` and `clean` set
  how long a set's items must sit untouched before they are offered.
- `grew` without an earlier scan shows how the volume's usage changed in its
  history and where the files written in the last week (or `--since`, up to
  30 days) are. Scans now track recent writes per folder.
- `top --since 7d` lists the largest files written in that time.

### Fixed
- A scan's cached result counted as fresh from when the scan started, so a
  long scan was stale by the time it finished and the next command scanned
  again.
- `grew` showed a folder whose change was spread over many small subfolders
  with its whole size change next to a different delta (e.g. "-22.2 GB" for
  "1.37 TB → 1.71 TB"); it now says the change is spread inside. Folders too
  small to record before read "new, or under 1 MB before" instead of
  "under 1.00 MB →".
- `scan --json` includes each folder's recent-write bytes.
- `.bin` files are no longer counted as AI models in `types`.
- The fill-up forecast now starts its trend after the latest cleanup. Fitting
  a line through a cleanup said "full in ~24 days" for a drive filling at
  20 GB/day with 11 GB free. Right after a cleanup it uses the rate from
  before, marked "at pre-cleanup rate", and under a day reads in hours.
- Running dscowboy twice within an hour no longer counts the same reading
  twice, which moved the forecast from ~24 to ~7 days between runs.
- "Needs you" rows in `junk` name the drive, so a Docker disk on D: isn't
  mistaken for C: space; the Recycle Bin row no longer starts with a stray dot.

## [0.6.0] - 2026-12-14

### Added
- `junk --under` and `clean --under` keep only findings inside the given
  folders, so a cleanup can be limited to one drive or project tree.
- `clean --safe-only` leaves out "review" findings even when detectors are
  named, e.g. `clean dev-artifacts --root E:\Code --safe-only`.
- `junk --root` and `clean --root` locate build artifacts in a scan saved in
  the last 24 hours when one covers the folder, instead of walking it again;
  each artifact is checked and measured on disk. `--fresh` walks the disk.
  The spinner shows how many project folders have been searched.
- `dupes` reads files on spinning hard disks one at a time (two at a time
  for the partial hash) instead of one per CPU core, which made the heads jump
  between files. Drives are detected on Windows and Linux.
- `dupes` remembers hashes between runs and reuses them while a file's size
  and modification time are unchanged; they are saved every minute, so an
  interrupted search keeps most of its work. `--fresh` reads every file again.
- When stderr isn't a terminal (a log file, another program), long commands
  print a progress line every 30 seconds instead of staying silent.
- A plan is saved after each action that runs, so an interrupted or killed
  `plan apply` leaves it marked "partial" with the finished actions recorded;
  applying it again offers only the rest.
- Python virtualenvs found with `--root` say how long their project has been
  idle (from `pyproject.toml`, `requirements*.txt`, lock files and `.py`
  files next to them), and are "in active use" when that was recent.

### Changed
- The README was rewritten, with illustrations of the output and the safety model.

### Fixed
- Docker: the cleanup step now runs `docker system prune --all`, so it frees
  the unused images `junk` counted as reclaimable (plans saved by 0.5 still
  run). When the engine isn't running, `junk` says so instead of reporting
  nothing; unused volumes are listed under "Needs you" with the commands to
  remove them, and are never deleted automatically. Reported sizes are no
  longer rounded down a byte.
- Docker Desktop disks moved to another drive (Settings > Resources > Disk
  image location) are found by `vdisks` and `junk wsl-disks`.
- `vdisks compact` stops Docker Desktop first (`docker desktop stop`) when it
  is running, because closing its window only hides it and its disk stays in
  use. `wsl` commands stop after 3 minutes instead of 30, and a failed or
  interrupted command says what happened, with WSL's own message.
- Volumes whose usage moves by less than 1 MB a day read "stable" instead of
  "shrinking 0 B/day".
- `--help` for `--diff` and `--include` no longer shows a stray argument name.
- Hard disk images (`.hdd`, `.hda`, `.chd`) are counted as disk images.
- Windows: `scan` counts a hard-linked file once instead of once per name
  (files of 64 KB or more; NTFS doesn't report link counts while listing a
  folder, so smaller files are still counted per name). Folders are listed
  with their file IDs in one call, and paths longer than 260 characters are
  scanned.
- `scan` counts sparse files (such as preallocated, unfinished downloads) and
  compressed files at the space they occupy instead of their length. On
  one drive, a few hundred GB of mostly empty downloads had been counted in
  full.

## [0.5.1] - 2026-12-12

### Changed
- The Windows `dscowboy.exe` now carries standard version information (product
  name, description, version and copyright) and an application manifest.

## [0.5.0] - 2026-12-12

First public release.

### Find wasted space
- `volumes` with a fill-up forecast built from usage history; `scan`, `top`,
  `types` and `stale`, with a scan cache so repeat queries are instant.
- `grew` and `scan --diff`: every scan keeps a compact record of folder sizes
  for 90 days, so you can see what grew or shrank since the previous scan or
  `--since 7d`.
- `junk`: two dozen detectors for temp files, the OS trash, browser caches,
  package managers (npm, yarn, pnpm, pip, uv, Go, Cargo, Gradle, Maven, NuGet,
  Composer, Bun, Homebrew, Conda), Docker, ML model caches, Xcode, GPU shader
  caches, crash dumps, old installers in Downloads and OS caches; with
  `--root`, build output such as `node_modules`, `target/` and `.venv`.
  Recently touched projects' build output is rated "review".
- `dupes`: size, then partial hash, then full SHA-256. Hard links and the same
  file reached twice count once; macOS cloud-only files are never downloaded.
- `vdisks` (Windows): finds WSL and Docker Desktop virtual disks and shows how
  to compact them; `vdisks compact`, from an Administrator terminal, shuts
  down WSL and compacts them with diskpart after you approve.
- `health`: SMART via `smartctl` (without waking sleeping disks), with native
  Windows, macOS and Linux fallbacks.

### Fix it safely
- `clean`, `dupes --plan`, `trash` and `vdisks compact` all follow plan →
  approve → execute, with a journal, `history` and `undo`.
- Approval happens only at an interactive terminal; there is no `--yes`. The
  approval screen escapes control and bidi characters, prints shortened rows
  in full, labels AI-written text and discards typed-ahead keys; Ctrl-C or EOF
  cancels cleanly (exit 4).
- Each action is re-checked just before it runs: the path must still exist,
  be unchanged and not be protected. The guard sees through junctions,
  symlinked parents, 8.3 short names and other aliases.
- A duplicate is trashed only while its kept copy still exists. Age-limited
  clears judge a folder by the newest file inside it and skip sockets, pipes,
  links, other users' files and files in use.
- Only built-in cleanup commands can run; `plan apply` refuses edited plans,
  plans that fail validation and plans older than 7 days.
- Undo never overwrites a file that has taken a restored item's place.
  Trash is refused on Windows removable drives, which have no Recycle Bin.
- Protected sets: Claude Code sessions and scratchpad are left alone by
  default (`dscowboy protect`, or `--include <set>` for one run).

### Ask the doctor (optional AI)
- `chat`, `ask` and `--explain` with Doc Bytewell, via Anthropic, Amazon
  Bedrock, OpenAI or a local Ollama model. The AI can only propose plans, and
  the paths it proposes always go to the trash.
- Per-provider privacy levels. Strict privacy replaces paths with handles,
  also in free text; switching provider or tightening privacy starts a fresh
  conversation. Ollama defaults to full privacy only for a local, non-cloud
  model.

### Install
- Binaries for Windows, macOS and Linux (amd64 and arm64), Homebrew
  (`brew install --cask bogware/tap/dscowboy`) and Scoop.

[0.6.0]: https://github.com/bogware/disk-space-cowboy/releases/tag/v0.6.0
[0.5.1]: https://github.com/bogware/disk-space-cowboy/releases/tag/v0.5.1
[0.5.0]: https://github.com/bogware/disk-space-cowboy/releases/tag/v0.5.0
