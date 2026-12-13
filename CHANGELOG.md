# Changelog

All notable changes are documented here. This project follows
[Semantic Versioning](https://semver.org/).

## [0.5.1] - 2026-12-12

### Changed
- The Windows `dscowboy.exe` now carries standard version information (product
  name, description, version and copyright) and an application manifest.
- Release builds compile one platform at a time.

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

[0.5.1]: https://github.com/bogware/disk-space-cowboy/releases/tag/v0.5.1
[0.5.0]: https://github.com/bogware/disk-space-cowboy/releases/tag/v0.5.0
