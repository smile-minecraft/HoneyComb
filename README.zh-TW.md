[English](./README.md) | 繁體中文

# HoneyComb

**HoneyComb** 是一個以純 Go 打造的跨平台 **Agentic Development Environment（ADE）**，採用 **Go Multi-Module Workspace（`go.work`）** 架構組織。專案整合了常駐領域助理 Bot、多專案 Agent Client Protocol（ACP）代理編排、內嵌任務治理與記憶引擎（**HiveWork**）、沙箱化子代理工蜂引擎（**WorkBee**）、原生 GPU 桌面工作台（**HoneyComb Studio**），以及基於 Go／MyGo 的行動伴侶端（**HoneyComb Companion**）。

## Monorepo 模組與單向依賴方向

全專案嚴格遵守單向依賴方向與零 `cgo`（`CGO_ENABLED=0`），並由 [`scripts/check.sh`](./scripts/check.sh) 透過 AST import 稽核、三平台傳遞依賴圖檢查與 `go.mod` 規則把關：

| 模組 | 獨立產出／執行檔 | 在 HoneyComb 中的角色 | 允許依賴的 Workspace 模組 |
| --- | --- | --- | --- |
| [`pkg/protocol`](./pkg/protocol) | Go 函式庫（僅用標準庫） | 跨模組共享的通訊協定、領域型別、遙測、插件與主題契約 | 無（僅限 Go `stdlib`） |
| [`hivework`](./hivework) | `hivework` CLI 與 stdio MCP 伺服器 | 任務／計畫狀態機、驗證閘門、三層混合記憶庫、遙測／逐字稿索引、評分卡引擎與 SmileWork 搬遷工具 | `pkg/protocol` |
| [`workbee`](./workbee) | `workbee` CLI、ACP 與 MCP 伺服器 | 沙箱工蜂／獨立審查蜂執行引擎（`bee_spawn`、`bee_status`、`bee_cancel`、`bee_broker_info`）、worktree 防護與資源節流 | `pkg/protocol` |
| [`honeycomb`](./honeycomb) | `honeycombd` 守護進程與 `hc` CLI | 統一控制面，於同程序串接 HiveWork 與 WorkBee，提供 ACP 宿主、MCP／Skill 仲介、插件宿主、PTY 管理與 Discord／Telegram Bot 閘道 | `pkg/protocol`、`hivework`、`workbee` |
| [`apps/desktop`](./apps/desktop) | `honeycomb-studio` 與 `honeycomb-desktop` | 原生 MyGo GPU 桌面工作台（`honeycomb-studio`）與無頭狀態診斷 CLI（`honeycomb-desktop`） | `pkg/protocol`、`honeycomb/pkg/...` |
| [`apps/mobile`](./apps/mobile) | `honeycomb-companion` 與 `honeycomb-mobile` | MyGo `ui/mobile` 行動伴侶端宿主（`honeycomb-companion`，支援 iOS／Android／桌面開發視窗）與無頭狀態 CLI（`honeycomb-mobile`） | `pkg/protocol`、`honeycomb/pkg/...` |

`hivework` 與 `workbee` 彼此平行、絕不互相匯入；`apps/desktop` 與 `apps/mobile` 為精簡客戶端，僅透過契約介面與 `honeycombd` 通訊，不得匯入 SQLite 驅動程式、`hivework` 或 `workbee`。

---

## 桌面工作台：HoneyComb Studio（`apps/desktop`）

**HoneyComb Studio** 是由 MyGo 原生 UI 工具包直接繪製的純 Go 桌面應用程式（無 `cgo`、無 WebView）。

### 建置與啟動

```sh
# 啟動 HoneyComb Studio（自動探測本機 honeycombd socket；無連線時自動進入示範模式）
go run ./apps/desktop/cmd/honeycomb-studio

# 或編譯獨立執行檔
CGO_ENABLED=0 go build ./apps/desktop/cmd/honeycomb-studio

# 常用旗標
go run ./apps/desktop/cmd/honeycomb-studio -demo
go run ./apps/desktop/cmd/honeycomb-studio -socket /path/to/honeycombd.sock
go run ./apps/desktop/cmd/honeycomb-studio -root /path/to/project -view kanban -deck files
go run ./apps/desktop/cmd/honeycomb-studio -render studio.png -view hex_map -theme midnight-plum-dark

# 無頭殼層檢查與狀態診斷
go run ./apps/desktop/cmd/honeycomb-desktop --check
go run ./apps/desktop/cmd/honeycomb-desktop --headless
```

未指定 `-demo` 時，`honeycomb-studio` 會依序探測 `$HONEYCOMB_SOCKET`、`-data-dir`／`$HONEYCOMB_DATA_DIR`、`~/.honeycomb/honeycombd.sock` 與 `$TMPDIR/honeycombd.sock`（亦可用 `-socket` 直接指定）。

### 主要功能

- **連線真實 `honeycombd` 與示範模式回退**：透過本機 Unix domain socket 連線 `honeycombd`，載入專案、會話、Bot、六角地圖、工作項目、通知、插件與主題快照並即時訂閱事件流。當偵測不到守護進程（或指定 `-demo`）時，自動進入內建**示範工作區（Demo Workspace）**並在狀態列清楚標示目前模式與原因。
- **四欄工作區架構**：
  1. **Rail**：專案切換槽位。
  2. **Sidebar**：主代理／子代理會話、領域 Bot 私訊與頻道清單。
  3. **Stage**：支援 `hex_map`（六角蜂巢任務全景）、`kanban`（看板）與 `conversation`（可折疊輪次工作群組對話）三種視圖。
  4. **Workspace Deck（可收合右側面板）**：專案檔案樹（含 Git 狀態）、唯讀程式碼編輯器、Split／Unified Git Diff 檢視器、Markdown／HTML 預覽、支援 xterm 控制碼的原生 PTY 終端機、GitHub Pull Request 面板（呼叫本機 `gh`）、關聯項目、裝置面板、側邊對話，以及插件貢獻面板。
- **VS Code 主題匯入與即時熱切換**：內建預設主題（`midnight-plum-dark`、`daylight-honeycomb`、`honeycomb-contrast`），並可解析匯入 VS Code 的 `*-color-theme.json`／`.jsonc` 主題檔，無需重啟即可熱切換全介面與語法著色。
- **插件 Manifest 與 Declarative UI**：依 `plugin.toml` 宣告的權限與工作區信任設定，透過 `pluginui` 驗證並繪製插件回傳的 `DeclarativeUINode` 介面樹。

---

## 行動伴侶端（`apps/mobile`）

行動端採用 Go 與 MyGo `ui/mobile`，由共用的無頭控制器（`apps/mobile/internal/app`）與具備斷線重連機制的連線層（`apps/mobile/internal/session` 與 `apps/mobile/internal/remote`）驅動。

### 目前範圍

- **四個底部頁籤**：`bots`、`hive`（可點擊的六角蜂巢地圖與 WorkBee 圖示、任務清單）、`approvals`（審批卡片支援同意／駁回按鈕與滑動手勢、底部抽屜 Diff 檢視器、兩段式緊急煞車 Kill Switch）以及 `usage`（額度與 Context 使用量儀表）。
- **連線安全策略**：預設僅接受 `https://` 與 `wss://` 端點；明文 `http://` 或 `ws://` 僅在 `127.0.0.1`／`::1` 且明確加上 `-allow-insecure-loopback` 時允許用於本機測試。配對密鑰透過 `HONEYCOMB_PAIRING_SECRET` 或介面配對表單傳入，僅保存於記憶體中。
- **無頭診斷 CLI**：`honeycomb-mobile -status` 可輸出協定版本、頁籤清單與端點政策狀態。

### 桌面開發視窗、手機建置與測試

```sh
# 在桌面開啟手機尺寸（390x844 DIP）開發視窗
go run ./apps/mobile/cmd/honeycomb-companion
go run ./apps/mobile/cmd/honeycomb-companion -tab approvals -theme daylight-honeycomb
go run ./apps/mobile/cmd/honeycomb-companion -render companion.png -tab usage

# 使用環境變數攜帶配對密鑰連線至 broker 事件流
HONEYCOMB_PAIRING_SECRET=... go run ./apps/mobile/cmd/honeycomb-companion \
  -endpoint wss://hive.example.ts.net/companion/events -session pair-1

# 無頭狀態檢查與單元測試（含 MyGo ui.NewTester 無視窗畫面測試）
go run ./apps/mobile/cmd/honeycomb-mobile -status
CGO_ENABLED=0 go test ./apps/mobile/...
```

若需使用 `mygo` CLI（`mygo@v1.0.0-beta.14`，iOS 需 Xcode、Android 需 Android SDK／NDK 與 JDK 17+）封裝手機端殼層，請參閱 [`apps/mobile/cmd/honeycomb-companion/README.md`](./apps/mobile/cmd/honeycomb-companion/README.md)。手機建置目標（`GOOS=ios`／`GOOS=android`）會由 MyGo 工具鏈啟用 cgo 連結原生殼層；其餘 Go workspace 建置、發行產物與 CI 建置工作皆維持 `CGO_ENABLED=0`（僅 race detector 測試階段以 `CGO_ENABLED=1` 執行 `go test -race`）。

---

## 後端服務與獨立 CLI 工具

### `hivework`

`hivework` 為零 `cgo`、純 Go 的治理引擎（SQLite 儲存採純 Go 實作）與 stdio MCP 伺服器（提供 23 個帶 MCP 標註的工具），支援以 `GOWORK=off` 獨立編譯。

```sh
# 資料庫路徑優先序：--db、$HIVEWORK_DB，預設為 .hivework/hivework.db
hivework status  [--db <path>] [--project <id>] [--list <n>] [--json]
hivework score   [--db <path>] [--role worker|reviewer|lead] [--model <name>] [--tags a,b] [--project <id>] [--json]
hivework search  [--db <path>] [--layer global|domain|project] [--domain <id>] [--project <id>] [--limit <n>] [--tag <t>] [--kind <k>] [--retired] [--json] <query>
hivework migrate --from-smilework <source.db> --db <target.db> [--domain <slug>] [--dry-run] [--json]
hivework mcp     [--db <path>]
hivework version
```

`hivework migrate` 支援無損、具冪等性的 SmileWork 資料庫搬遷（包含工作項目、知識庫、訊號筆記、執行紀錄與歷史事件，重複執行會略過已搬遷列），且強制要求指定 `--db` 或 `HIVEWORK_DB`。

### `honeycombd` 與 `hc`

`honeycombd` 為背景守護進程，預設監聽本機 Unix domain socket 提供 JSON-RPC 服務（可透過 `--addr` 選配開啟需驗證的本機迴路 TCP 監聽，例如 `127.0.0.1:7727`），並整合 ACP 宿主、MCP／Skill 仲介、插件宿主、PTY 管理與 Discord／Telegram Bot 閘道。

```sh
# 直接啟動或透過 hc start 啟動／檢查配置
honeycombd [--data-dir <dir>] [--socket <path>] [--db <file>] [--addr <host:port>] [--version]
hc start [--check] [--data-dir <dir>] [--socket <path>] [--db <file>] [--addr <host:port>]

# 控制面常用子命令（支援 --socket、$HONEYCOMB_SOCKET 或 $HONEYCOMB_DATA_DIR/honeycombd.sock）
hc status [--json]
hc work list [--project <id>] [--parent <id>] [--owner <name>] [--status <name>] [--limit <n>] [--json]
hc notify [--json]
hc notify read [--id <id>] [--count <n>] [--domain <name>] [--project <id>] [--channel <id>] [--json]
hc events [--after <seq>] [--limit <n>] [--follow] [--json]
hc pair [--name <device>] [--json]
hc revoke <device-id>
hc plugin list|enable <id>|disable <id> [--json]
hc theme get|set <theme-id> [--json]
hc version [--json]
```

### `workbee`

`workbee` 可執行單次沙箱工蜂任務、透過 stdio 提供 ACP 或 MCP 伺服器，並檢查本機沙箱與 Git 環境。

```sh
workbee run    --prompt <text> [--role worker|reviewer] [--model <id>] [--worktree <dir>] [--branch <name>] [--scope <glob>] [--allowed-preset <cmd>] [--data-dir <dir>] [--work-id <id>] [--project-id <id>] [--max-steps <n>] [--time-limit <dur>] [--json]
workbee acp    [--data-dir <dir>] [--model <id>] [--worktree <dir>] [--branch <name>] [--scope <glob>] [--allowed-preset <cmd>] [--work-id <id>] [--project-id <id>]
workbee mcp    [--data-dir <dir>] [--model <id>] [--worktree <dir>] [--branch <name>] [--scope <glob>] [--allowed-preset <cmd>] [--work-id <id>] [--project-id <id>]
workbee doctor [--json] [--data-dir <dir>]
workbee version
```

---

## 整合與驗證方式

本機與 CI（[`.github/workflows/ci.yml`](./.github/workflows/ci.yml)）共用同一套驗證腳本：

```sh
# 1. 靜態防護：gofmt、go vet、三層模組依賴方向稽核、倉庫衛生與 UI 零 Emoji 檢查
bash scripts/check.sh

# 2. 全六個模組的純 Go（CGO_ENABLED=0）單元測試
bash scripts/test.sh

# 3. 完整驗證閘門（亦可指定單一階段：check | race | isolation | cross-build）
bash scripts/verify.sh

# 4. 於目前平台以 CGO_ENABLED=0 建置 7 支發版 CLI 並執行版本／狀態 smoke 驗證
bash scripts/release-smoke.sh
```

[`scripts/verify.sh`](./scripts/verify.sh) 各階段說明：

| 階段 | 執行內容 |
| --- | --- |
| `check` | 執行 [`scripts/check.sh`](./scripts/check.sh) |
| `race` | 對全六個模組執行 `CGO_ENABLED=1 go test -race` |
| `isolation` | 以 `GOWORK=off CGO_ENABLED=0` 建置並測試 `pkg/protocol`、`hivework` 與 `workbee`（透過暫存 `-modfile` 連結本機 `pkg/protocol`，不污染追蹤中的 `go.mod`） |
| `cross-build` | 以 `CGO_ENABLED=0` 交叉編譯 `darwin/arm64`、`linux/amd64` 與 `windows/amd64` |

[`.github/workflows/ci.yml`](./.github/workflows/ci.yml) 在每次推送或 PR 至 `main` 時執行六個工作：`check`、`test`、`standalone-isolation`、`cross-build`、`release-snapshot`，以及涵蓋三個 runner（`ubuntu-latest`、`macos-latest`、`windows-latest`）執行 `bash scripts/release-smoke.sh` 的 `host-smoke` 矩陣。

### 環境變數控制的真實 CLI ACP Smoke 測試

`honeycomb/internal/acp` 中的 `TestRealProviderCLISmoke` 會對本機已安裝的 Provider CLI（`opencode`、`claude`、`pi`、`codex`、`antigravity`）執行真實 ACP `Initialize` 與 `NewSession` 探測（每個子測試逾時上限 15 秒）：

```sh
# 探測已安裝 CLI 的 ACP initialize 與 session/new（未安裝的 CLI 會略過）
HONEYCOMB_ACP_SMOKE=1 go test -v ./honeycomb/internal/acp -run TestRealProviderCLISmoke

# 額外送出一輪短 Prompt（"Reply with the single word ok."）
HONEYCOMB_ACP_SMOKE=1 HONEYCOMB_ACP_SMOKE_PROMPT=1 go test -v ./honeycomb/internal/acp -run TestRealProviderCLISmoke

# 嚴格模式：已安裝的 CLI 若在 Start/Initialize/NewSession/Prompt 失敗則直接 fail（不再 skip）
HONEYCOMB_ACP_SMOKE=1 HONEYCOMB_ACP_SMOKE_STRICT=1 go test -v ./honeycomb/internal/acp -run TestRealProviderCLISmoke
```

- `HONEYCOMB_ACP_SMOKE=1`：啟用 `TestRealProviderCLISmoke`（未設定時跳過）。`PATH` 上找不到執行檔的 CLI 仍會略過。
- `HONEYCOMB_ACP_SMOKE_PROMPT=1`：在 `NewSession` 後進一步執行 `client.Prompt(...)`。
- `HONEYCOMB_ACP_SMOKE_STRICT=1`：將已安裝 CLI 於 `Start`、`Initialize`、`NewSession`、`Prompt` 階段的錯誤由 `t.Skipf` 轉為 `t.Fatalf`。

---

## 發版流程

[`.goreleaser.yaml`](./.goreleaser.yaml) 定義了以 `CGO_ENABLED=0` 建置 7 支執行檔（`hivework`、`workbee`、`honeycombd`、`hc`、`honeycomb-desktop`、`honeycomb-studio`、`honeycomb-mobile`）跨 3 個平台（`darwin/arm64`、`linux/amd64`、`windows/amd64`）的產出矩陣，共 21 份 `.tar.gz` 壓縮檔與 `honeycomb_<version>_checksums.txt`（`sha256`）。

執行本機發版預檢與主機 smoke 驗證（不建立 tag、不發佈）：

```sh
# 驗證 .goreleaser.yaml、21 份 snapshot 壓縮檔、SHA-256 校驗碼與本機執行檔
bash scripts/release-snapshot.sh

# 於目前平台以 CGO_ENABLED=0 建置 7 支發版 CLI 並執行版本／狀態 smoke 驗證
bash scripts/release-smoke.sh
```

[`scripts/release-snapshot.sh`](./scripts/release-snapshot.sh) 會執行 `goreleaser check`、於隔離暫存目錄執行 `goreleaser release --snapshot --clean --skip=publish`、逐一檢查 21 份執行檔／壓縮檔／SHA-256 校驗碼，並在本機對應平台上對 7 支執行檔執行非互動式 smoke 檢查；`scripts/release-smoke.sh` 則在暫存目錄以 `CGO_ENABLED=0` 建置 7 支發版 CLI 並於目前主機執行版本／狀態指令驗證。CI 會同時執行 `release-snapshot` 與三平台 `host-smoke` 矩陣（`ubuntu-latest`、`macos-latest`、`windows-latest`）。

**Draft Release 自動化流程**（`.github/workflows/release.yml`）：

1. **僅在推送根目錄 `v*` tag 時觸發**（獨立 Go 子模組 tag 如 `hivework/v*`、`workbee/v*`、`honeycomb/v*` **不會**觸發此 workflow）。
2. 先執行 `bash scripts/verify.sh` 與 `bash scripts/release-snapshot.sh` 通過完整發版前驗證。
3. 執行 `goreleaser release --clean`（預設僅具讀取權限，僅 release job 取得 `contents: write`）建立 **draft** GitHub Release，附上 21 份 `.tar.gz` 壓縮檔與 `honeycomb_<version>_checksums.txt`。
4. 須經人工審核 draft release 的封存檔、校驗碼與發版說明後才可正式發佈。

**Tag 命名規範**（詳見 [`.goreleaser.yaml`](./.goreleaser.yaml)）：

- 根專案發版 tag：`v*`（觸發 `.github/workflows/release.yml` 建置全部 7 支執行檔並建立 GitHub Release 草稿）。
- 獨立 Go 子模組 tag：`hivework/v*`、`workbee/v*`、`honeycomb/v*`（不會觸發 `.github/workflows/release.yml`）。

> **目前發版狀態**：發版自動化（`.github/workflows/release.yml`）、三平台 CLI host smoke CI 與 [v0.1.0 發版說明](./CHANGELOG.md) 皆已就緒並完成建置鏈路驗證；但**尚未推送 `v0.1.0` git tag、尚未建立或發佈 GitHub Release，也未對外發佈或部署上線。** 完整條目與限制請參閱 [`CHANGELOG.md`](./CHANGELOG.md)。

---

## 已知限制

- **實證平台與裝置驗證**：互動式桌面端實機驗證僅於 **macOS `arm64`** 執行。CI 的 `host-smoke` 矩陣會在 `ubuntu-latest`、`macos-latest` 與 `windows-latest` runner 上實際執行 `bash scripts/release-smoke.sh`，驗證 7 支 CLI 執行檔的建置與版本／狀態指令；但 **Linux 與 Windows GUI 執行行為，以及 iOS 與 Android 手機端打包仍未進行實機、VM 或模擬器（Simulator／Emulator）驗證**，僅以 `CGO_ENABLED=0` 交叉編譯、單元測試與 MyGo `ui.NewTester`／`-render` 無視窗畫面測試覆蓋。
- **Bot 閘道測試範圍**：Discord 與 Telegram 適配器目前僅以**本機 HTTP／WebSocket 協議替身**（涵蓋訊息發送、Forum Topic、審批卡片按鈕回呼，以及透過 `HONEYCOMB_TELEGRAM_API_URL` 指定本機 Bot API 伺服器）進行整合驗證，尚未以真實憑證連線外部 Discord／Telegram 線上服務。
- **ACP Smoke 探測範圍**：`TestRealProviderCLISmoke` 受環境變數 gate 控制；本機實測僅 `opencode` 單跑 prompt 通過，完整多代理測試會觸及 15 秒逾時上限，其餘 CLI（`claude`、`pi`、`codex`、`antigravity`）因本機未安裝或逾時而略過。
- **行動伴侶端狀態回寫與儲存**：依 [`apps/mobile/cmd/honeycomb-companion/README.md`](./apps/mobile/cmd/honeycomb-companion/README.md) 所記，目前同意／駁回／Kill Switch 操作會寫入本機控制器並觸發宿主 hook（僅記錄 log），尚未建立回傳指令至 `honeycombd` 的回寫通道；配對密鑰僅存於記憶體（未實作 Keychain／Keystore 持久化）；`bots` 頁籤需由宿主透過 `BotsState.ApplyBots` 注入資料。

---

## 貢獻與文件導覽

- [發版更新日誌（CHANGELOG.md）](./CHANGELOG.md)
- [貢獻規範與架構標準（CONTRIBUTING.md）](./CONTRIBUTING.md)
- [行動伴侶端宿主說明（honeycomb-companion README）](./apps/mobile/cmd/honeycomb-companion/README.md)
- [授權條款（MIT）](./LICENSE)
