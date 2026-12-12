# Changelog

All notable changes are documented here. This project follows
[Semantic Versioning](https://semver.org/).

## [Unreleased]

### Added
- Space analysis: `volumes` (with fill-up forecast), `scan`, `top`, `types`, `stale`, with a scan cache.
- Junk detection across temp files, OS trash, browser and package-manager caches,
  Docker, ML model caches, dev build artifacts, old installers and OS caches.
- `clean`, `dupes`, `trash`: plan → approve → execute, with a journal and `undo`.
- `health`: SMART via smartctl, with native Windows, macOS and Linux fallbacks.
- AI (opt-in): `chat`, `ask` and `--explain` with Doc Bytewell, via Anthropic,
  Amazon Bedrock, OpenAI or Ollama; per-provider privacy levels.
- `config`, `auth` (OS keychain) and `providers` commands.
- Protected sets: Claude Code sessions and scratchpad are left alone by default;
  `dscowboy protect on|off <set>`, `protect.<set>` in the config, or `--include <set>`
  for one run. Cleanups clear around protected items instead of refusing.
- `claude-sessions` junk detector (offered only when that protection is off).
- `grew` and `scan --diff`: every scan keeps a compact record of folder sizes
  (90 days), so you can see what grew or shrank since the previous scan or
  `--since 7d`. The AI gets a matching `what_grew` tool.
- `vdisks` (Windows): finds WSL and Docker Desktop virtual disks and shows how
  to compact them; `vdisks compact`, run from an Administrator terminal, shuts
  down WSL and compacts them with diskpart after you approve. A `wsl-disks`
  junk detector points at large ones.
- Install with Homebrew (`brew install --cask bogware/tap/dscowboy`) or Scoop.

### Safety
- The guard checks every spelling of a path: junctions, symlinked parents,
  8.3 short names and `C:\Documents and Settings` resolve before the check,
  and protections registered through an alias also match the real path.
- Only built-in cleanup commands can run; `plan apply` refuses edited plans,
  plans that fail validation and plans older than 7 days.
- A duplicate is trashed only while its kept copy still exists.
- Age-limited clears judge a folder by the newest file inside it and skip
  sockets, pipes, links and other users' files.
- Undo never overwrites a file that has taken a restored item's place, and
  items trashed again after an undo stay restorable.
- Trash is refused on Windows removable drives (no Recycle Bin).
- The approval screen escapes control and bidi characters, prints shortened
  rows in full, labels AI-written text and discards typed-ahead keys;
  Ctrl-C or EOF cancels cleanly (exit 4).
- Paths proposed by the AI always go to the trash.

### Privacy
- Strict privacy also turns paths in free text into handles; usernames are
  masked only as whole words; `--explain` titles are redacted.
- Switching provider or tightening privacy starts a fresh conversation, also
  when resuming a session.
- Ollama defaults to `full` privacy only for a local host and non-cloud model.

### Changed
- `dupes` treats hard links and the same file reached twice as one file,
  honors `scan.exclude`, and never reads macOS dataless cloud files.
- Recently touched projects' build output is rated "review".
- Hugging Face cleanup targets `hub` and `datasets` only, keeping the token.
- Volumes are queried in parallel with a timeout; `smartctl` no longer wakes
  sleeping disks and reports its warning bits.
- AI: old tool results are trimmed, Anthropic caches the conversation prefix,
  Ollama gets a 32k context and unique tool-call IDs, and quoted numbers in
  tool arguments are accepted.

### Fixed
- Clearing the temp folder no longer is skipped by the pre-run guard check on Linux (`/tmp`).
- `junk` no longer waits 20 seconds when Docker Desktop is installed but stopped.
- Junk category totals now add up to the reported total.
