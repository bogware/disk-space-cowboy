# Roadmap

North star: **save you time by saving you space.**

## v1 (in progress)

- [x] Design ([docs/DESIGN.md](docs/DESIGN.md))
- [ ] Space analysis: volumes, scan, top, types, stale, scan cache
- [ ] Cleanup: junk detectors, clean, dupes, trash, plans, undo, history
- [ ] Disk health: smartctl + OS fallbacks, fill-up forecast
- [ ] LLM providers: Anthropic, Bedrock, OpenAI, Ollama
- [ ] Agent with HITL plan proposals and per-provider privacy
- [ ] `chat` REPL with saved sessions, `ask`, `--explain`
- [ ] CI and GoReleaser release pipeline

## Later

- **Backups** — removed from v1 scope. May come back one day as a native,
  content-addressed snapshot engine (or orchestration of restic/borg/Time
  Machine/File History) once the cleanup core is rock solid.
- `watch` mode: periodic free-space and health checks with notifications.
- Token/cost meter for cloud providers.
- More providers: Vertex AI, Azure/Foundry, OpenAI-compatible Chat Completions servers
  (LM Studio, vLLM), non-Claude Bedrock models via Converse.
- Full-screen TUI (`chat --tui`) with a live usage sidebar.
- Similar-image / near-duplicate media detection.
- Package-manager distribution (Homebrew, Scoop/winget, deb/rpm).
- Scheduled cleanup recipes (still HITL: prepare plans, notify for approval).
