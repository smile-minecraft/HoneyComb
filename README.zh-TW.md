[English](./README.md) | 繁體中文 | [简体中文](./README.zh-CN.md) | [日本語](./README.ja.md)

# HoneyComb

HoneyComb 是一套本機優先的桌面程式開發工作區（**HoneyComb Studio**）與背景服務（`honeycombd`）。它把你電腦上原本就在用的 CLI 編程代理——Claude Code、Codex、OpenCode、Pi、Antigravity、Gemini CLI 等——收進同一個原生視窗裡，一次整合對話、任務看板、六角形進度圖、檔案與 Diff 檢視、終端機、GitHub Pull Request，以及支援 iOS TestFlight 與網頁版的手機端 Companion。

整套系統以純 Go 建置（無需 cgo），全數在你的電腦本機運行；各個代理依然沿用你原本的帳號、訂閱與權限設定。

![HoneyComb Studio 對話檢視，含行內 Diff、檔案樹與程式碼預覽](./docs/images/studio-conversation.png)

## HoneyComb 是什麼（以及不是什麼）

- **沿用你自己的代理與訂閱**：HoneyComb 不提供模型，也沒有雲端帳號。每個代理都使用你在它自家 CLI 裡登入的帳號、方案與端點。
- **不疊加重複的核准層**：代理能做什麼、何時要問你，全依各代理自己的權限設定決定。Studio 只負責呈現代理發出的權限提示，並在需要你介入時送出通知。
- **本機優先、不外傳使用遙測**：對話紀錄、設定、本機診斷指標與加密金鑰都留在你的硬碟（預設於 `~/.honeycomb`），HoneyComb 不會將任何使用遙測或分析資料傳送到外部伺服器。
- **獨立工作複本不等於系統沙箱**：開啟「獨立工作複本」會為對話建立專屬 Git worktree 與分支，方便整理改動，但程式仍以你的使用者權限執行。若需要作業系統層級沙箱隔離，請使用內建的 **WorkBee** 代理（支援 macOS Seatbelt / Linux 沙箱）。

## 安裝方式

最新版本：**`0.3.1`**（`2027-01-01`），請前往 [GitHub Releases](https://github.com/smile-minecraft/HoneyComb/releases) 下載安裝檔與壓縮檔。

### macOS（Apple Silicon）

1. 從 [GitHub Releases](https://github.com/smile-minecraft/HoneyComb/releases) 下載 `HoneyComb_Studio_0.3.1_darwin_arm64.dmg`。
2. 開啟磁碟映像檔，將 **HoneyComb Studio.app** 拖進 **應用程式（Applications）**。
3. 應用程式已通過 Apple 簽章與公證，內建 `honeycombd`、`hc`、`hivework` 與 `workbee`，並支援 App 內簽章自動更新（若從 `0.1.0` 升級，需先手動下載一次）。

### iOS Companion（TestFlight）與網頁版

**HoneyComb Companion** 讓 iPhone 或 iPad 與電腦配對，隨時追蹤即時對話、回覆代理提問與決策卡片、停止進行中的回合、查看專案檔案、開啟終端機，以及檢視本機 Bot 與各供應商額度。

- **iOS TestFlight**：每次發版（`v*` tag）都會自動建置、簽章並上傳最新版至 App Store Connect（TestFlight）。受邀加入 TestFlight 測試群組的使用者可直接安裝；尚未取得邀請者，可改用瀏覽器網頁版或自行從原始碼建置。
- **瀏覽器網頁版（WebAssembly）**：執行 `bash scripts/build-companion-web.sh`（預設輸出至 `dist/companion-web`），再將該目錄複製到 `<data-dir>/web`（`honeycombd` 啟動時讀取）並啟用遠端閘道，或直接以 `honeycombd -addr 127.0.0.1:7727 -web-dir dist/companion-web` 啟動，即可透過已驗證的閘道網址存取。
- **從原始碼建置（iOS / Android）**：使用 `mygo` 打包手機端或本機上傳 TestFlight 的完整步驟，請參閱 [apps/mobile/cmd/honeycomb-companion/README.md](./apps/mobile/cmd/honeycomb-companion/README.md)。

### Windows 與 Linux

從 [GitHub Releases](https://github.com/smile-minecraft/HoneyComb/releases) 下載 `windows/amd64` 或 `linux/amd64` 壓縮檔，把 `honeycombd` 放在 `honeycomb-studio` 旁邊或加入 `PATH`。目前尚未提供圖形安裝程式，使用前請先參考[已知限制](#已知限制)。

### 首次啟動

1. 先在終端機安裝並登入至少一個支援的編程代理 CLI。
2. 開啟 **HoneyComb Studio**，兩步驟精靈會檢查各代理是否就緒、讓你按需選擇性安裝缺少的 ACP 連接器（npm 連接器需有 Node.js），接著選取專案資料夾就能開始對話。
3. 想先逛逛介面、不啟動背景服務？執行 `honeycomb-studio -demo` 即可進入展示工作區。

## 主要功能

### 多代理與多帳號管理

- **內建代理目錄**：支援 Claude Code、Codex、OpenCode、Pi、Antigravity、Amp、oh-my-pi、OpenClaw、WorkBee，以及 Cline、Cursor Agent、Gemini CLI、Goose、Kimi Code、Kiro、Qwen Code 與任意自訂 stdio ACP 代理。
- **獨立新對話設定頁**：開新對話時在專屬頁面選擇專案、代理、帳號、模型與思考深度，系統會自動記住各代理與帳號上次的選擇。
- **多帳號隔離**：可在 **設定 → 代理與 ACP** 為 Claude Code、Codex、Pi、Qwen Code、Kimi Code 與 Cline 管理多組隔離帳號，不影響本機主目錄設定。
- **獨立工作複本**：可為單一對話建立專屬 Git worktree 與分支，右側工作區面板會隨對話自動切換，刪除對話時若尚有未提交或未推送改動會主動提醒。

### 對話、附件與本機 Bot

- **互動式對話串**：即時串流回覆、工具步驟、行內 Diff 與互動 GenUI 卡片；支援編輯重試、在回合進行中插話引導（steer），以及 WorkBee 中斷後從上一個檢查點續跑。
- **多類型附件**：可直接貼上、拖放或選取最多 8 個檔案（單張圖片上限 3840 KiB、其他單檔上限 10 MiB、總計 20 MiB；過大的 PNG/JPEG 截圖會自動等比縮小），支援圖片、UTF-8 文字檔、PDF、Office 與壓縮檔，全於本機處理。
- **原生本機 Bot**：在 **設定 → Bot** 建立擁有獨立工作區與提示詞的自訂本機 Bot，可在 Studio 或手機端對話並直接處理升級提問。

### 視覺化任務追蹤：六角形進度圖與看板

中央主畫面可自由切換 **對話**、**六角形進度圖（Hex Map）**（即時呈現計畫節點與 WorkBee 狀態）與 **任務看板（Task Board）**（欄位追蹤，點擊卡片可在置中彈窗檢視完整細節與驗收條件）。

![HoneyComb Studio 六角形進度圖，顯示任務狀態與 WorkBee 工作狀態](./docs/images/studio-hex-map.png)

![HoneyComb Studio 任務看板](./docs/images/studio-kanban.png)

### 右側工作區面板

可在對話旁隨時展開或收合常用開發工具：

- **檔案、程式碼與 Diff**：帶 Git 狀態標記的檔案樹、唯讀程式碼檢視器，以及支援 40 種以上語言與設定檔語法高亮的分欄／統一 Diff。
- **隔離瀏覽器**：以獨立的系統 WebView 開啟 `http`/`https` 網頁（提供手機／平板／桌面寬度切換與「清除資料」，封鎖下載與敏感權限），並可透過 **Docs** 預覽專案內的 Markdown 與 HTML。
- **原生終端機**：完整的 xterm 相容 PTY 終端機（Windows 採 ConPTY），支援 CJK 寬字元與 Emoji 對齊、輸入法組字與捲動回看。
- **GitHub Pull Request**：透過本機 `git` 與 `gh` CLI 直接在視窗內建立、檢視、審查（Comment / Approve / Request changes）與合併 PR。

### 多代理協作與整機資源治理

- **代理派工與合併列車**：主代理可平行指派任務給 WorkBee 或其他代理（自動檢查檔案範圍衝突並採雙執行池限流），並將乾淨的 PR 排入同一分支的合併列車依序合併。
- **單一資源預算**：`honeycombd` 在整台電腦共用一套 MCP 連線池、共用工具鏈快取、寫入時複製（CoW）依賴目錄、高負載指令閘道與儲存回收治理器，避免多代理同時運作拖垮系統。

### 主題、字體、語系與通知

- **內建四語系**：支援英文、繁體中文（`zh-TW`）、簡體中文（`zh-CN`）與日文（`ja`）即時切換，並支援匯入外部 JSON 語言包。
- **主題與字體設定**：內建四套主題並支援匯入 VS Code 主題檔；設定頁提供已安裝字體搜尋選單與即時介面／Diff／終端機預覽，預設內建 Inter 與 Fira Code，並支援介面縮放（`Cmd/Ctrl` + `=` / `-` / `0`）。
- **額度儀表與系統通知**：集中檢視各供應商額度視窗（工作階段、每週、每月）與上下文用量，代理完成或等待回覆時會送出系統通知與 Dock 未讀數字。

## 配對手機端

遠端存取預設關閉。要連線 **HoneyComb Companion**（iOS TestFlight 或網頁版）：

1. 在 **設定 → Mobile Companion** 開啟遠端閘道（或執行 `honeycombd -addr 127.0.0.1:7727`；若要同時提供網頁版，請先將網頁包放進 `<data-dir>/web` 再啟動，或改用 `honeycombd -addr 127.0.0.1:7727 -web-dir dist/companion-web`）。
2. 透過你自己掌控的 HTTPS 私人通道（例如 `tailscale serve`）轉發該本機埠口。
3. 在 Studio 或終端機執行 `hc pair` 產生 5 分鐘一次性配對碼，輸入至手機端即完成配對。

已配對裝置受嚴格白名單保護：僅能讀取專案、對話、紀錄與檔案、發起對話並傳送純文字訊息、查詢本機 Bot 並回覆代理提問／Bot 升級請求／決策卡片、停止回合及操作限定專案終端機；建立或修改 Bot、帳號、金鑰與系統設定一律留在電腦本機。隨時可用 `hc revoke <device-id>` 立即撤銷裝置權限。

## 隱私與安全

- **本機儲存**：所有狀態預設存放於 `~/.honeycomb`（可用 `-data-dir` 或 `HONEYCOMB_DATA_DIR` 變更），僅限目前帳號存取。
- **加密憑證**：API 金鑰與 Token 以 AES-256-GCM 加密存於 `credentials.enc`，解密金鑰由作業系統鑰匙圈保管（在無鑰匙圈的環境或指定 `-credential-key file` 時，會改存於僅限本帳號可讀的金鑰檔），絕不交給第三方編程代理。
- **明確授權的網路連線**：對外連線僅發生於你設定的模型／代理、主動安裝的 ACP 連接器、macOS 選用的每日簽章更新檢查、本機 `git`/`gh` 操作，以及你在瀏覽器面板開啟的網址。
- **瀏覽器隔離**：瀏覽器面板無 Go 橋接且無法存取 App 內容，全面封鎖檔案下載、非 HTTP 協定與相機／麥克風／位置／通知權限。

## 已知限制

- **主要實測平台**：完整互動桌面測試僅涵蓋 macOS Apple Silicon（`darwin/arm64`）。Windows 與 Linux 已提供編譯產物並通過 CI 與 CLI 煙霧測試，但尚未於實機人工驗證圖形介面。
- **Windows 上的 WorkBee**：由於 Windows 缺乏對應的檔案系統與網路沙箱機制，WorkBee 在 Windows 上會拒絕執行沙箱指令；其他編程代理不受影響。
- **畫布無障礙支援**：六角形進度圖與任務看板採畫布繪製，個別節點與卡片尚未支援鍵盤逐一導覽與螢幕閱讀器（Studio 其餘區域皆已支援）。
- **Discord 與 Telegram Bot**：兩項轉接器目前僅於本機協定模擬環境測試，尚未經由雲端實機驗證。

## 從原始碼建置與進階文件

需要 **Go 1.27.5+**（全專案採 `CGO_ENABLED=0` 建置）：

```sh
CGO_ENABLED=0 go build ./apps/desktop/cmd/honeycomb-studio
CGO_ENABLED=0 go build ./honeycomb/cmd/honeycombd
CGO_ENABLED=0 go build ./honeycomb/cmd/hc
./honeycomb-studio
```

想深入查閱 CLI、架構或打包細節：

- [CLI 與打包參考](./docs/cli.md) — 全部 8 支執行檔參數、使用者層級背景服務（`honeycombd service`）、macOS DMG 與 iOS TestFlight／網頁打包
- [多代理協作指南](./docs/orchestration.md) — 不重疊批次派工、併發配額、工作複本與 PR 合併列車
- [資源治理架構](./docs/resource-architecture.md) — 共用 MCP 連線池、工具鏈快取、儲存治理與設定熱重載
- [Mobile Companion 指南](./apps/mobile/cmd/honeycomb-companion/README.md) — 手機端建置、配對與 iOS TestFlight 打包設定
- [WorkBee 獨立使用指南](./workbee/README.md) — 獨立建置與執行 `workbee`
- [貢獻與架構規範](./CONTRIBUTING.md) — 模組相依規則、驗證腳本與開發流程
- [版本變更紀錄](./CHANGELOG.md) | [安全政策](./SECURITY.md) | [授權條款（MIT）](./LICENSE)

## 第三方字體授權

HoneyComb Studio 內嵌 **Inter** 與 **Fira Code** 的 Latin 子集可變 TTF 字體（CJK 與 Emoji 回退至作業系統字體），兩者皆依 SIL Open Font License 1.1 授權：[Inter](./THIRD_PARTY_LICENSES/Inter-OFL.txt)、[Fira Code](./THIRD_PARTY_LICENSES/FiraCode-OFL.txt)。
