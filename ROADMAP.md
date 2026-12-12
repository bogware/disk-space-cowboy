# Roadmap

North star: **save you time by saving you space.**

## 0.5 — first public release

- [x] Design ([docs/DESIGN.md](docs/DESIGN.md))
- [x] Space analysis: volumes, scan, top, types, stale, scan cache
- [x] Cleanup: junk detectors, clean, dupes, trash, plans, undo, history
- [x] Disk health: smartctl + OS fallbacks, fill-up forecast
- [x] LLM providers: Anthropic, Bedrock, OpenAI, Ollama
- [x] Agent with HITL plan proposals and per-provider privacy
- [x] `chat` REPL with saved sessions, `ask`, `--explain`
- [x] `grew` / `scan --diff`: what changed since an earlier scan
- [x] `vdisks`: find and compact WSL and Docker Desktop disks (Windows)
- [x] CI, GoReleaser releases, Homebrew cask and Scoop manifest

## Toward 1.0

- Interactive folder browser (ncdu-style) to drill in and mark items for the trash.
- Remember file hashes between `dupes` runs, so rescans of big libraries are fast.
- Replace duplicates with hard links (or reflinks) instead of trashing them.
- Show allocated size next to file size (compression, sparse and cloud files).
- winget, deb and rpm packages.

## Later

- **Backups** — out of scope for now. May come back one day as a native,
  content-addressed snapshot engine (or orchestration of restic/borg/Time
  Machine/File History) once the cleanup core is rock solid.
- `watch` mode: periodic free-space and health checks with notifications.
- Token/cost meter for cloud providers.
- More providers: Vertex AI, Azure/Foundry, OpenAI-compatible Chat Completions servers
  (LM Studio, vLLM), non-Claude Bedrock models via Converse.
- Full-screen TUI (`chat --tui`) with a live usage sidebar.
- Similar-image / near-duplicate media detection.
- Scheduled cleanup recipes (still HITL: prepare plans, notify for approval).
