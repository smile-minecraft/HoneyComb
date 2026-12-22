[English](./README.md) | 繁體中文

# HoneyComb

HoneyComb 是一套以純 Go 打造的桌面開發工作台（`HoneyComb Studio`）與本機背景服務（`honeycombd`）。它透過 Agent Client Protocol（ACP）執行你電腦上已經裝好的寫程式代理，並把對話、任務看板、蜂巢任務圖、檔案樹、差異檢視、終端機與 GitHub Pull Request 集中在同一個視窗。

Studio 使用 MyGo 原生介面繪製，沒有 WebView，也不需要 cgo。各代理沿用你原本的帳號、訂閱與權限設定，HoneyComb 不會額外加上核准關卡：執行指令或改檔前要不要詢問，完全由代理自己的設定決定；當代理需要你回答問題時，視窗會跳出選項並通知你。

這套工具適合已經在終端機使用 Claude Code、Codex、OpenCode、Pi 或 Gemini CLI 的開發者，在同一個桌面環境裡管理對話、檢查程式碼變更與追蹤任務進度。

![HoneyComb Studio 對話檢視，包含行內差異、檔案樹與程式碼預覽](./docs/images/studio-conversation.png)

## 安裝方式

`0.1.0` 已於 2026-12-19 發布，目前正在準備 `0.2.0`（尚未發布）。請前往 [GitHub Releases](https://github.com/smile-minecraft/HoneyComb/releases) 下載已發布的版本。

### macOS（Apple Silicon）

1. 從 Releases 下載 macOS 映像檔（`.dmg`）。
2. 開啟映像檔，將 `HoneyComb Studio.app` 拖入「應用程式」資料夾。
3. 從 `0.2.0` 開始，App 已經內含 `honeycombd`、`hc`、`hivework` 與 `workbee`，不需要另外下載背景程式。

`0.1.0` 的映像檔沒有經過 Apple 公證，第一次開啟會被 macOS 擋下，請到「系統設定」的「隱私權與安全性」按「強制打開」。本頁介紹的是 `0.2.0`；在它發布之前，請[從原始碼建置](#從原始碼建置命令列工具與架構)才能使用下面的全部功能。

### Windows 與 Linux

1. 從 Releases 下載對應 `windows/amd64` 或 `linux/amd64` 的 CLI 壓縮檔（`honeycombd`、`hc`、`hivework`、`workbee`、`honeycomb-desktop`、`honeycomb-mobile`）與未打包的 `honeycomb-studio` 執行檔，或自行從原始碼建置。
2. 將 `honeycombd` 放在 `honeycomb-studio` 旁邊、加入 `PATH`，或以環境變數 `HONEYCOMBD_BIN` 指定路徑。
3. 目前尚未提供 Windows 與 Linux 的安裝檔；使用 macOS 以外的圖形介面之前，請先閱讀[已知限制](#已知限制)。

### 寫程式代理前置準備

開始對話前，請先在終端機安裝並登入至少一個支援 ACP 的代理 CLI，或於首次開啟精靈時依提示準備。若使用的代理需要透過 npm 安裝 ACP 銜接程式（例如 Claude Code、Codex 或 Pi），請先安裝 Node.js 讓系統有 `npm` 可用。

## 首次使用

第一次開啟 HoneyComb Studio 時，程式會自動啟動 `honeycombd` 並開啟兩步驟設定精靈：

1. 代理檢查：列出本機已偵測到的代理、可立即使用的項目與缺少的元件。若代理已安裝本體但缺少 ACP 銜接程式（`Claude Code`、`Codex` 或 `Pi`），按一下按鈕即可透過本機 `npm` 將銜接套件安裝到 `~/.honeycomb/connectors`（需要 Node.js）。
2. 選擇專案：挑選專案資料夾（不強制要求是 Git 儲存庫）或接續既有專案。完成後會直接進入該專案的新對話，游標就定位在輸入框中。

每個對話都會直接在你選定的專案資料夾內執行代理。如果想先體驗介面而不啟動背景服務或寫入資料，可以使用 `-demo` 旗標啟動。

## 主要功能

### 支援的寫程式代理

`honeycombd` 內建的 ACP 代理目錄定義於 `honeycomb/internal/acp/registry.go`：

- 核心清單：Claude Code（`claude-agent-acp`）、Codex（`codex-acp`）、OpenCode（`opencode acp`）、Pi（`pi-acp`）、Antigravity（`agy acp`）、Amp（`amp-acp`）、oh-my-pi（`omp acp`）、OpenClaw（`openclaw acp`）與 WorkBee（`workbee acp`）。
- 社群清單：Cline、Cursor Agent、Gemini CLI、Goose、Kimi Code、Kiro 與 Qwen Code。
- 自訂代理：可自行註冊任何支援 stdio ACP 協定的執行檔。

### 三種主要檢視

中央工作區可切換三種檢視方式：

- 對話（Conversation）：即時串流代理訊息、工具呼叫步驟、行內差異與互動卡片，並在代理詢問權限時直接回覆。
- 蜂巢圖（Hex Map）：以六角網格呈現 HiveWork 任務計畫狀態，並顯示執行中的 WorkBee 工蜂。
- 任務看板（Task Board）：依狀態欄位瀏覽與管理工作項目。

![HoneyComb Studio 蜂巢圖檢視，顯示各任務節點與 WorkBee 工蜂](./docs/images/studio-hex-map.png)

![HoneyComb Studio 任務看板檢視](./docs/images/studio-kanban.png)

### 右側工作面板

右側面板可隨時收合，提供以下分頁與工具：

- 檔案（Files）：顯示專案檔案樹、Git 狀態標記與下方程式碼預覽。
- 編輯器與差異（Editor / Diff）：唯讀程式碼檢視器與 Split / Unified Git 差異檢視。
- 瀏覽（Browser）：預覽專案內的 Markdown／HTML 檔案，或連線至本機迴路開發伺服器（`localhost`、`127.0.0.1`、`::1`）。
- 終端機（Terminal）：在專案資料夾內開啟原生 PTY 終端機。
- Pull Request：透過本機 `gh` CLI 列出目前 GitHub 儲存庫的開啟中 PR。
- 其他面板：關聯項目、裝置面板、側邊對話，以及受信任工作區插件（`plugin.toml`）宣告的介面。

### 通知、主題、無障礙、更新與服務管理

- 系統通知與 Dock 數字：當代理完成回合、失敗或停下來等待你的回覆時，Studio 會發出系統通知並更新 Dock 未讀數字（你正在看該對話時不會重複通知）。點擊通知會直接開啟對應對話並標記為已讀。
- 鍵盤與螢幕閱讀器操作：視窗外框、側邊欄、檔案樹、設定、通知中心與設定精靈的所有控制項皆具備標籤、角色與鍵盤焦點。蜂巢圖與看板畫布內部的個別項目目前除外，詳見[已知限制](#已知限制)。
- 主題切換與匯入：內建三款主題（`midnight-plum-dark`、`daylight-honeycomb`、`honeycomb-contrast`），也支援匯入 VS Code 的 `*-color-theme.json`／`.jsonc` 檔案並即時熱切換。
- 背景服務生命週期：結束 Studio 時會一併停止它啟動的 `honeycombd`（若仍有代理正在執行會先詢問確認）；如果是你手動啟動的 `honeycombd`，Studio 不會將它關閉。若 Studio 啟動的背景服務意外中斷，也會自動重新啟動。
- 簽章更新：透過 macOS 打包發行的 Studio 會從 GitHub Releases 檢查更新，並在驗證簽章後才安裝；自動檢查與自動安裝皆可在設定中關閉。

## 資料存放與隱私

HoneyComb 預設將所有本機資料寫入 `~/.honeycomb`，包含 SQLite 資料庫（`honeycomb.db`）、設定檔（`settings.json`、`studio.json`）、對話紀錄（`sessions.json`）、通知（`notifications.json`）、執行日誌（`logs/honeycombd.log`）與一鍵安裝的銜接套件（`connectors/`）。可使用 `-data-dir` 或環境變數 `HONEYCOMB_DATA_DIR` 更改路徑。這個資料夾只有你的帳號能開啟。

你輸入的 API 金鑰、存取權杖與 Bot 權杖會加密存放在 `credentials.enc`。開啟它的金鑰放在系統鑰匙圈；系統沒有鑰匙圈時，改放在只有你的帳號能讀取的檔案。舊版 `settings.json` 裡的金鑰會在第一次啟動時自動搬過去。除了 WorkBee，其他代理都拿不到這些金鑰。如果讀不到已存的金鑰，設定頁會說明原因，並讓你重新輸入。

HoneyComb 不會收集或傳送任何遙測與使用統計資料。程式只在以下情況發起對外網路連線：

- 你設定的代理、模型供應商與 Bot：代理透過你自己的帳號連線各自服務；若設定 WorkBee 模型或 Discord／Telegram Bot，則連線至你指定的服務端點。
- 一鍵安裝 ACP 銜接程式：在精靈或設定點擊安裝時，會呼叫本機 `npm` 執行 `npm install --prefix <data-dir>/connectors --ignore-scripts --no-audit --no-fund`。
- 自動更新檢查：已簽章打包的 macOS Studio 啟用自動檢查時，每日會向 GitHub Releases（`smile-minecraft/HoneyComb`）查詢最新版本，不傳送任何使用者資訊。
- Pull Request 面板：檢視 PR 時會執行你本機已安裝的 `gh` CLI。
- 瀏覽預覽面板：僅允許讀取專案內的 `file://` 檔案與本機迴路網址（`localhost`、`127.0.0.1`、`::1`），外部網址會被擋下。

## 已知限制

- 平台實測範圍：互動式桌面端驗證僅於 macOS Apple Silicon（`darwin/arm64`）進行。Windows 與 Linux 目前僅提供 CLI 壓縮檔與未打包的 Studio 執行檔，沒有安裝程式；自動化測試會在 Windows 上實際執行 `honeycombd` 與 Studio 連線測試，但 Windows 與 Linux 的圖形介面皆尚未經過人工實機驗證。
- Windows 上的 WorkBee：WorkBee 在 Windows 上會拒絕執行指令，因為系統沒有辦法讓它把指令限制在專案資料夾內並隔離網路。其他代理不受影響。
- 畫布無障礙限制：蜂巢圖與任務看板是以單一畫布繪製，畫布內部的個別任務格子與卡片尚無法以鍵盤或螢幕閱讀器逐一選取。
- Discord 與 Telegram Bot：兩者的適配器僅在本機 HTTP／WebSocket 協議替身測試過，尚未連線真實的 Discord 或 Telegram 線上服務驗證。

## 手機伴侶端（原始碼預覽）

`apps/mobile`（`honeycomb-companion`）目前僅提供原始碼預覽，沒有上架商店、沒有預先建置的手機安裝檔，已在 iOS Simulator（iPhone 17、iOS 27.2）上搭配真的 `honeycombd` 實際跑過配對、看對話、回答詢問、停止回合與自動重連，但尚未在實體手機或 Android Emulator 上測試過。

手機端以一次性配對碼連線，可以即時查看對話、回答代理的詢問，以及停止進行中的回合；重新開啟時會自動連回同一台電腦。電腦端需自行執行以下步驟：

1. 使用本機迴路 TCP 監聽啟動背景服務：`honeycombd -addr 127.0.0.1:7727`
2. 透過你自己的 HTTPS 轉送工具（例如 `tailscale serve`）將該埠轉發出去。
3. 在電腦上執行 `hc pair` 產生一次性配對碼，於手機 app 輸入完成配對。

手機端的建置與執行方式請參閱 [apps/mobile/cmd/honeycomb-companion/README.md](./apps/mobile/cmd/honeycomb-companion/README.md)。

## 從原始碼建置、命令列工具與架構

HoneyComb 需要 Go 1.27.5 以上版本，全專案以 `CGO_ENABLED=0` 編譯，分為六個 Go Workspace 模組：

```sh
# 編譯 Studio、它會啟動的背景服務與 hc 命令列工具
CGO_ENABLED=0 go build ./apps/desktop/cmd/honeycomb-studio
CGO_ENABLED=0 go build ./honeycomb/cmd/honeycombd
CGO_ENABLED=0 go build ./honeycomb/cmd/hc

# 啟動 Studio，它會使用同一個資料夾裡的 honeycombd
./honeycomb-studio

# 或開啟內建示範工作區，不需要背景服務
go run ./apps/desktop/cmd/honeycomb-studio -demo
```

專案包含以下七支執行檔：

- `honeycomb-studio`：原生桌面工作台。
- `honeycomb-desktop`：無頭狀態與設定檢查工具（`--check`、`--headless`）。
- `honeycombd`：本機背景服務，負責 Unix socket JSON-RPC、ACP 代理對話、HiveWork、WorkBee、PTY 終端機、插件與 Bot 閘道。
- `hc`：控制面命令列工具（`start`、`status`、`work`、`notify`、`events`、`pair`、`revoke`、`plugin`、`theme`、`version`）。
- `hivework`：可獨立建置的任務治理、驗證閘門、三層知識庫與評分卡 CLI 及 stdio MCP 伺服器。
- `workbee`：可獨立建置的沙箱工蜂與審查蜂 CLI（`run`、`acp`、`mcp`、`doctor`）。
- `honeycomb-mobile`：行動端連線政策與無頭狀態檢查 CLI。

延伸閱讀與開發者文件：

- [命令列與原始碼建置參考（docs/cli.md）](./docs/cli.md)：完整列出七支執行檔旗標、macOS `.dmg` 打包步驟、驗證腳本與發版自動化流程。
- [貢獻規範與架構標準（CONTRIBUTING.md）](./CONTRIBUTING.md)：純 Go 單向依賴規則、測試與 UI 標準及提交流程。
- [發版更新日誌（CHANGELOG.md）](./CHANGELOG.md)：`0.1.0` 發版摘要與 `0.2.0` 異動整理。
- [授權條款（MIT）](./LICENSE)
