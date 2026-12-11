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

### Fixed
- Clearing the temp folder no longer is skipped by the pre-run guard check on Linux (`/tmp`).
