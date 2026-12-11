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
