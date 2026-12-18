English | [繁體中文](./README.zh-TW.md)

# HoneyComb

**HoneyComb** is a pure-Go, cross-platform **Agentic Development Environment (ADE)** that unifies persistent domain assistant bots (Work, Life, Study), multi-project ACP agent orchestration, automated MCP/Skill management, and hexagonal swarm visualization.

It is organized as a **Go Multi-Module Workspace (`go.work`)** so **HiveWork** and **WorkBee** can be used independently as standalone CLI/MCP/ACP binaries or embedded in-process inside the unified **HoneyComb** control plane.

## Modules

| Module | Standalone Usage | Embedded Role in HoneyComb |
| --- | --- | --- |
| [`pkg/protocol`](./pkg/protocol) | Shared wire/domain types | Zero-dependency contract shared across all modules |
| [`hivework`](./hivework) | Standalone `hivework` CLI & MCP server (tasks, memory, scoring) | Native governance, hybrid project memory & automated scorecard engine |
| [`workbee`](./workbee) | Standalone `workbee` CLI, ACP & MCP worker engine | High-concurrency sandboxed workers & independent reviewers |
| [`honeycomb`](./honeycomb) | `honeycombd` daemon & `hc` CLI | Unified three-tier orchestrator, ACP host, MCP/Skill broker & Bot gateway |
| [`apps/desktop`](./apps/desktop) | Native GPU desktop ADE (macOS, Linux, Windows via MyGo) | Hexagonal Hive Map & multi-project workbench |
| [`apps/mobile`](./apps/mobile) | Mobile companion app (iOS, Android via MyGo `ui/mobile`) | Remote hive monitor, diff viewer & approval client |

## Architecture Principles

- **Three-Tier Agent Hierarchy**: Persistent Domain Bots (`bot`) -> Project Lead Agents (`lead`) -> Ephemeral WorkBee Workers & Independent Reviewers (`subagent`).
- **Any ACP Agent**: Pluggable across Claude Code, Antigravity, OpenCode, Pi, Codex, and WorkBee.
- **Runtime MCP & Skill Broker**: Centralized MCP connection pooling, per-session protocol-level permission firewalls, and lazy-loaded skills.
- **Pure Go (`CGO_ENABLED=0`)**: Fast incremental builds, minimal disk footprint across parallel worktrees, and first-class cross-compilation for macOS, Linux, and Windows.

## Quick Verification

```sh
go test ./pkg/protocol/... ./hivework/... ./workbee/... ./honeycomb/... ./apps/desktop/... ./apps/mobile/...
```

## License

MIT
