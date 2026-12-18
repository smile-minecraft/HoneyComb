[English](./README.md) | 繁體中文

# HoneyComb

**HoneyComb** 是一個以純 Go 打造的跨平台 **Agentic Development Environment（ADE）**，將常駐領域 Bot（工作／生活／學習）、多專案 ACP 代理編排、自動化 MCP／Skill 管理與六角蜂巢可視化介面融為一體。

本倉庫採用 **Go Multi-Module Workspace（`go.work`）** 設計，使 **HiveWork** 與 **WorkBee** 既能各自獨立安裝與執行（CLI／MCP／ACP），也能在 **HoneyComb** 控制面內以同程序零延遲方式直接整合。

## 模組結構

| 模組 | 獨立使用形態 | 在 HoneyComb 中的角色 |
| --- | --- | --- |
| [`pkg/protocol`](./pkg/protocol) | 共享領域與通訊契約 | 全模組共用的零外部依賴基礎型別 |
| [`hivework`](./hivework) | 獨立 `hivework` CLI 與 MCP 伺服器（任務、記憶、評分） | 原生任務閘門、混合式專案記憶與自動化評分引擎 |
| [`workbee`](./workbee) | 獨立 `workbee` CLI、ACP 與 MCP 子代理引擎 | 高併發沙箱工蜂與獨立審查蜂執行引擎 |
| [`honeycomb`](./honeycomb) | `honeycombd` 背景守護進程與 `hc` CLI | 三層監督編排器、統一 ACP 宿主、MCP／Skill 仲介與 Bot 閘道 |
| [`apps/desktop`](./apps/desktop) | 原生 GPU 桌面 ADE（基於 MyGo，支援 macOS／Linux／Windows） | 六角蜂巢全景地圖（Hive Map）與多專案編碼工作台 |
| [`apps/mobile`](./apps/mobile) | 行動伴侶端（基於 MyGo `ui/mobile`，支援 iOS／Android） | 遠端蜂巢監控、Diff 檢視與審批介面 |

## 核心設計原則

- **三層代理分層**：領域常駐 Bot（`bot`）→ 專案主代理（`lead`）→ 短生命週期 WorkBee 工蜂與獨立審查蜂（`subagent`）。
- **適用所有 ACP Agent**：可自由插拔 Claude Code、Antigravity、OpenCode、Pi、Codex 與 WorkBee。
- **執行期 MCP／Skill 自動管理**：統一 MCP 連線池、依角色與專案動態投射虛擬 MCP 防火牆，以及按需懶載入 Skill。
- **全棧純 Go（`CGO_ENABLED=0`）**：秒級增量編譯、極低多 Worktree 磁碟佔用，原生跨平台建置 macOS、Linux 與 Windows 單一靜態執行檔。

## 快速驗證

```sh
go test ./pkg/protocol/... ./hivework/... ./workbee/... ./honeycomb/... ./apps/desktop/... ./apps/mobile/...
```

## 授權條款

MIT
