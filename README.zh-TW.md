[English](./README.md) | 繁體中文

# HoneyComb

HoneyComb 是一套以純 Go 打造的桌面開發工作台（`HoneyComb Studio`）與本機背景服務（`honeycombd`）。它透過 Agent Client Protocol（ACP）執行你電腦上已經裝好的寫程式代理，並把對話、任務看板、蜂巢任務圖、檔案樹、差異檢視、終端機與 GitHub Pull Request 集中在同一個視窗。

Studio 使用 MyGo 原生介面繪製，不需要 cgo。各代理沿用你原本的帳號、訂閱與權限設定，HoneyComb 不會額外加上核准關卡：執行指令或改檔前要不要詢問，完全由代理自己的設定決定；當代理詢問權限或需要你回答問題時，視窗會顯示選項並通知你。在右側「瀏覽（Browser）」面板開啟網頁時，則透過作業系統提供的 WebView（macOS 為 `WKWebView`、Windows 為 `WebView2`、Linux 為 `WebKitGTK`）以隔離的非信任工作階段載入。

這套工具適合已經在終端機使用 Claude Code、Codex、OpenCode、Pi 或 Gemini CLI 的開發者，在同一個桌面環境裡管理對話、檢查程式碼變更與追蹤任務進度。

## HoneyComb 不是什麼

- 不是模型供應商：HoneyComb 不內建模型也不代管帳號。每個代理都使用你在自己 CLI 裡登入的帳號、訂閱與服務端點。
- 不是 Git 的替代品：HoneyComb 只是驅動你本機的 `git` 與 `gh`。提交、分支與 pull request 都留在你的儲存庫與代管平台上。
- 不額外加上自己的核准層：代理可以做什麼、什麼時候先詢問，由代理自己的設定決定。Studio 會顯示代理提出的權限提示，並在代理發問時通知你，但不會在代理自身設定之外再加上第二套權限系統。
- 工作複本不是沙箱：對話的工作樹（worktree）是以你的身分執行、可存取你磁碟的 Git 工作樹，代理依自己的權限模式仍然可以讀寫它之外的檔案。請把工作複本當成協作中的工作複本與隔離的檔案檢視，而不是安全邊界。（macOS Seatbelt 沙箱屬於 WorkBee 與 `--local-ipc`，見[資料存放與隱私](#資料存放與隱私)。）

![HoneyComb Studio 對話檢視，包含行內差異、檔案樹與程式碼預覽](./docs/images/studio-conversation.png)

## 安裝方式

最新版本是 `0.3.1`，於 2026-12-31 發布，請前往 [GitHub Releases](https://github.com/smile-minecraft/HoneyComb/releases) 下載。

### macOS（Apple Silicon）

1. 從 Releases 下載 macOS 映像檔（`.dmg`）。
2. 開啟映像檔，將 `HoneyComb Studio.app` 拖入「應用程式」資料夾。
3. App 已經內含 `honeycombd`、`hc`、`hivework` 與 `workbee`，不需要另外下載背景程式。

映像檔已經過簽章與 Apple 公證。如果你正在使用 `0.1.0`，請手動下載一次 `0.3.1`，因為 `0.1.0` 沒有更新功能；之後的版本可以直接在 App 內更新。

### Windows 與 Linux

1. 從 Releases 下載對應 `windows/amd64` 或 `linux/amd64` 的發行壓縮檔（`honeycombd`、`hc`、`hivework`、`workbee`、`honeycomb-desktop`、`honeycomb-studio`、`honeycomb-mobile` 與 `honeycomb-companion`），或自行從原始碼建置。
2. 將 `honeycombd` 放在 `honeycomb-studio` 旁邊、加入 `PATH`，或以環境變數 `HONEYCOMBD_BIN` 指定路徑。
3. 目前尚未提供 Windows 與 Linux 的安裝檔；使用 macOS 以外的圖形介面之前，請先閱讀[已知限制](#已知限制)。

### 寫程式代理前置準備

開始對話前，請先在終端機安裝並登入至少一個支援 ACP 的代理 CLI，或於首次開啟精靈時依提示準備。若使用的代理需要透過 npm 安裝 ACP 銜接程式（例如 Claude Code、Codex 或 Pi），請先安裝 Node.js 讓系統有 `npm` 可用。

## 首次使用

第一次開啟 HoneyComb Studio 時，程式會自動啟動 `honeycombd` 並開啟兩步驟設定精靈：

1. 代理檢查：列出本機已偵測到的代理、可立即使用的項目與缺少的元件。若代理已安裝本體但缺少 ACP 銜接程式（`Claude Code`、`Codex` 或 `Pi`），按一下設定按鈕會請 `honeycombd` 安裝它。安裝銜接程式屬於自願加入（opt-in）：沒有帶 `optIn: true` 的 `acp.install` 會被拒絕，因此在你主動要求之前不會下載任何東西；安裝會呼叫你本機的 `npm`，所以需要 Node.js。銜接程式會裝到 `<data-dir>/tools/<agent-id>/<version>/`；安裝一律保留 `--ignore-scripts`（確實需要安裝腳本的套件必須連同釘選的 SHA-256 一起列入允許清單），在已知釘選雜湊時會驗證執行檔的 SHA-256 並在不符合時刪除整個資料夾，也可以改為指定既有的執行檔路徑而不下載，並在新的版本記錄到 `current.json` 之後移除舊版本資料夾。
2. 選擇專案：挑選專案資料夾（不強制要求是 Git 儲存庫）或接續既有專案。完成後會直接進入該專案的新對話，游標就定位在輸入框中。

預設情況下，對話會直接在你選定的專案資料夾內執行代理。如果想先體驗介面而不啟動背景服務或寫入資料，可以使用 `-demo` 旗標啟動。

- 對話各自的工作副本：開新對話時可在輸入框上方開啟「Own working copy」，讓該對話在 `<data-dir>/worktrees/sessions/<sessionID>` 擁有獨立的 Git worktree 與分支。
- 儲存庫條件：專案資料夾必須是已有至少一筆 commit 的非 bare Git 儲存庫，否則開關會維持停用並說明原因。
- 右側工作面板跟隨切換：切換對話時，右側工作面板（檔案、編輯器、差異、終端機、Pull Request）會跟著切到該對話的工作副本或專案資料夾。
- 刪除時確認未提交變更：刪除對話時，若其工作副本仍有未提交、未追蹤或未推送的變更，會詢問要保留或刪除該工作副本與分支。

## 主要功能

### 支援的寫程式代理

`honeycombd` 內建的 ACP 代理目錄定義於 `honeycomb/internal/acp/registry.go`：

- 核心清單：Claude Code（`claude-agent-acp`）、Codex（`codex-acp`）、OpenCode（`opencode acp`）、Pi（`pi-acp`）、Antigravity（`agy acp`）、Amp（`amp-acp`）、oh-my-pi（`omp acp`）、OpenClaw（`openclaw acp`）與 WorkBee（`workbee acp`）。
- 社群清單：Cline、Cursor Agent、Gemini CLI、Goose、Kimi Code、Kiro 與 Qwen Code。
- 自訂代理：可自行註冊任何支援 stdio ACP 協定的執行檔。
- 對話如何啟動：`honeycombd` 一律透過 ACP 啟動代理（`honeycomb/internal/acp`）。目錄項目與銜接程式都可以宣告自己支援的 ACP 協定版本範圍（最小、最大與偏好版本），主機依這個範圍協商，而不是假設對方跟自己說同一版。目錄項目宣告的環境變數覆寫會先經過閘門：會改變載入器或直譯器啟動方式的變數名稱（`LD_PRELOAD`、`PATH`、`NODE_OPTIONS`、`PYTHONPATH`、`GIT_SSH_COMMAND` 等）一律拒絕，敏感數值則需要明確確認。當代理在初始化時宣告終端機登入方式，用戶端可以在終端機執行它指定的指令完成登入。
- 原生 driver 套件：`honeycomb/internal/nativedriver` 直接與 Claude Code（stream-json 模式）和 Codex（codex app-server 協定）對話，並提供兩者的供應商執行期型別（其中包含把 Codex 速率限制快照轉成配額桶的探測）。它目前是附有自身測試的套件，尚未進入對話啟動路徑：`honeycombd` 仍然透過 ACP 啟動每一個對話，套件之外也還沒有任何程式引用它。

### 三種主要檢視

中央工作區可切換三種檢視方式：

- 對話（Conversation）：即時串流代理訊息、工具呼叫步驟、行內差異與互動卡片，並在代理詢問權限時直接回覆。
  - 選擇模型與思考強度：在訊息輸入框下方直接挑選代理的模型（`Model`）與思考強度（`Thought level`），選項超過 8 個時提供搜尋框。系統會依代理與帳號記住上次選擇供下次新對話使用；執行中的對話變更後將於下一則訊息生效。
  - 多個代理帳號與新對話選帳號：對於支援以官方環境變數隔離設定目錄的代理（`Claude Code` 使用 `CLAUDE_CONFIG_DIR`、`Codex` 使用 `CODEX_HOME`、`Pi` 使用 `PI_CODING_AGENT_DIR`），可在「設定 → Agents & ACP」新增、重新命名、於隔離的 Studio 終端機登入，或移除帳號（可選是否刪除設定資料夾）；開新對話時可直接在輸入框下方選擇要使用的帳號。
  - 貼上與拖入圖片：支援在輸入框貼上剪貼簿圖片、拖入圖片檔或按附加按鈕選檔（支援 PNG、JPEG、GIF、WebP；每則訊息最多 8 個附件、圖片單張上限 3840 KiB、其他檔案單檔上限 10 MiB、總計上限 20 MiB；過大的 PNG／JPEG 截圖會自動等比例縮圖至最長邊 2576 像素內重新編碼）。送出後於對話紀錄顯示縮圖，點擊可全螢幕檢視（按 `Esc` 關閉）。
  - Lead 提示詞注入與系統內建技能：
    - 每個新開啟的代理對話會在開始首輪對話時，於送往代理的首則訊息前附加精簡的英文系統提示詞（`<honeycomb_context>`），但不寫入對話紀錄或對話氣泡；由 `ResumeID` 接續的既有對話不會重複注入。
    - 頂層對話以 `lead` 角色啟動（接收雙池配額、協作規則與受 token 上限約束的技能索引），派出的子對話則只接收精簡的 `worker` 範圍邊界指示。程式碼、指令、檔案路徑、識別字、commit 與 PR 一律維持英文，解釋與回覆語言則依設定的「Response language」（`auto`、`en`、`zh-TW`、`zh-CN`、`ja` 或最長 64 字元的自訂語言）加上最多 8 KiB 的額外規則控制。
    - 支援動態 MCP 的代理會開箱即取得 `honeycomb-cap`（`honeycombd mcp-cap`），即使尚未設定外部 MCP 伺服器也能運作：`lead` 會話可使用 `hivework_work_create` 與 `hivework_work_ready`（支援 `disjointBatch`），並透過 `honeycomb_skill_load` 依需載入 5 支純英文 ASCII 內建技能（`genui-authoring`、`honeycomb-lead-protocol`、`honeycomb-swarm-decompose`、`honeycomb-wave-merge-review`、`honeycomb-bugfix-repro`；磁碟同名技能優先權仍高於內建）。內建技能同時會以唯讀模式物化於 `<data-dir>/state/builtin-skills` 並投影至隔離帳號的 `skills/` 資料夾，不碰宿主家目錄。
    - 可在「設定 → Agents & ACP」或透過 `hc prompt`（`show`、`set`、`preview`）調整開關、回覆語言、額外規則與即時預覽；已配對的遠端裝置只能唯讀檢視與預覽，無法修改本機規則。
  - 代理互相派工與蜂群編排：
    - 代理可透過 `honeycombd` 內建的 `honeycomb-dispatch` MCP 伺服器（`list_agents`、`start_task`、`start_swarm_batch`、`get_task`、`wait_tasks`、`send_message`、`stop_task`）把工作派給其他代理，派出的對話會掛在側欄原對話底下。
    - 派工並發分為兩個獨立資源池：`workbee` 工蜂預設為單一對話 16 個、全體合計 24 個（硬上限 32），其餘同儕代理則預設為單一對話 4 個、全體合計 8 個（硬上限 16），可在「設定 → Agents & ACP」或以 `hc dispatch quota`（`show`、`set`）即時調整。
    - `start_swarm_batch` 可一次扇出最多 20 個任務（預設採用 `workbee` 與獨立工作副本），在啟動任何任務前先靜態檢查批次內及同專案執行中任務的 `scope_paths` 是否重疊，有衝突就整批退回；`wait_tasks`（`any` 或 `all` 模式）以事件喚醒取代輪詢等待。被派出的子代理不能再往下派工，且代理只能查看或停止自己派出的工作。
    - 可於「設定 → Agents & ACP」切換「Let agents hand work to other agents」開關；不支援動態 MCP 的代理會照常執行而不掛載派工工具。
    - 執行期轉向（Steer）與錯誤斷點續接：主代理可用 `steer_task`（或使用者用 `hc session steer`）對執行中的任務下達轉向訊息；若代理接受 `session/steer` 則走 `in_flight` 在下一步驟邊界注入，否則由 daemon 自動降級為受控 `interrupt_and_resume`，同時保留已完成步驟的檢查點與工作副本。若 WorkBee 執行因模型錯誤（`-32011`）失敗，對同一個任務送出續跑訊息（`send_message` / `dispatch.send`）即可載入最後一個檢查點，在同一個工作副本接續而不必重做已完成步驟。
    - 跨代理合併列車：`hc pr train enqueue <pr>...`（或 `honeycomb_pr_train_enqueue` 工具）會把任一主代理的 Pull Request 放進每條基準分支共用的同一條佇列。列車會把互不衝突、且落後於基準分支的 PR 組成批次一次落地，衝突或超出範圍的 PR 單獨拒絕，並在合併後釋放已合併 PR 對應的乾淨任務工作副本。
- 蜂巢圖（Hex Map）：以六角網格呈現 HiveWork 任務計畫狀態，並顯示執行中的 WorkBee 工蜂。
- 任務看板（Task Board）：依狀態欄位瀏覽與管理工作項目。

![HoneyComb Studio 蜂巢圖檢視，顯示各任務節點與 WorkBee 工蜂](./docs/images/studio-hex-map.png)

![HoneyComb Studio 任務看板檢視](./docs/images/studio-kanban.png)

### 右側工作面板

右側面板可隨時收合，提供以下分頁與工具：

- 檔案（Files）：顯示專案檔案樹、Git 狀態標記與下方程式碼預覽。
- 編輯器與差異（Editor / Diff）：唯讀程式碼檢視器與 Split / Unified Git 差異檢視，支援 MyGo 內建語言及 Blood（`.blood`）與另外 40 種程式語言與設定檔格式的高亮顯示（包含 Elixir、Erlang、Haskell、OCaml、F#、Clojure、Julia、PowerShell、LaTeX、Solidity、Nim、Crystal、Odin、Gleam、Elm、D、Fortran、Pascal、Ada、Assembly、GLSL/HLSL/WGSL/Metal、Prisma、Starlark、Just、Nushell、CUE、VHDL、Astro 等）。
- 瀏覽（Browser）：在隔離的系統 WebView 中開啟 `http` 與 `https` 網頁，提供上一頁、下一頁、重新載入／停止、網址列、以系統瀏覽器開啟（`Open in system browser`）、清除資料（`Clear data`）與寬度切換（`Mobile` 為 390 px、`Tablet` 為 768 px、`Desktop` 為面板寬度；網頁比面板寬時會等比例縮小，比例顯示在網頁標題旁）。`Docs` 選單可開啟專案內 Markdown／HTML 檔案的本機預覽，並顯示專案內的 PNG、JPEG、GIF 與 WebP 圖片；遠端圖片只顯示名稱，不會下載。在沒有系統 WebView 的環境（例如無頭算繪，或 Windows 缺少 `WebView2`／Linux 缺少 `WebKitGTK`）會顯示提示卡片與系統瀏覽器開啟按鈕，並維持專案 Markdown／HTML 預覽功能。
- 終端機（Terminal）：透過 `honeycombd` 在專案資料夾內開啟原生 PTY 終端機（Windows 使用 `ConPTY`），支援 `Restart` 重啟、xterm 相容 VT 繪製、256 色與真彩色輸出、中日韓寬字元與 emoji 雙格對齊、系統輸入法（IME）組字、捲動回看（`Shift+PageUp` / `Shift+PageDown` 或滑鼠捲動），並在指定字型未安裝時自動回退至系統等寬字型（示範模式 `-demo` 下不提供）。
- Pull Request：透過本機 `git` 與 `gh` CLI 直接在視窗內建立、檢視、審查與合併 GitHub Pull Request（不經過 shell 執行）：勾選變更檔案、填寫 commit 訊息、分支名稱、基準分支、標題、說明與 Draft 狀態，依序 commit、push 並開立 PR（失敗時可從中斷步驟接續）；檢視 PR 說明、檢查狀態、討論串、變更檔案與 diff；送出 `Comment`、`Approve` 或 `Request changes`；並在確認合併方式與所檢視的 head commit SHA 後，依儲存庫允許的合併方式（`Squash`、`Merge` 或 `Rebase`）完成合併。回到面板或視窗時，若清單或開啟中的 PR 已超過 30 秒未更新，會在背景重新讀取。
- 其他面板：關聯項目、裝置面板、側邊對話，以及受信任工作區插件（`plugin.toml`）宣告的介面。

### HiveWork 與 WorkBee

- HiveWork 驗證合約與衛生檢查：執行 `hivework verify-contracts [--root <dir>] [--json]` 可掃描工作區專案檔並輸出建議的 `.hivework/verify-contracts.json` 設定（支援多子專案的 `dir` 欄位與 Blood 的 `blood check`、`blood test`、`blood lint`），過程中不執行指令也不寫入檔案；送審前也會依語言掃描 `@ts-ignore`、`eslint-disable`、`//nolint` 等繞過指示。
- WorkBee 沙箱快取與工具鏈規則：WorkBee 會把各工具鏈快取（`Go`、`npm`/`pnpm`/`yarn`/`bun`、`pip`/`uv`/`ruff`/`mypy`/`pytest`、Cargo target、Gradle 與暫存目錄）移出專案目錄，集中存放於 `<data-dir>/cache/toolchains/<project>`，並自動清理超過 7 天未使用或超出 4 GiB 總上限的快取（`GOMODCACHE` 與 `CARGO_HOME` 維持原位）。唯讀 WorkBee 支援 Blood（`blood check`、`blood test`、`blood fmt --check`）及 30 多種語言工具鏈的唯讀檢查／測試指令，並阻擋安裝、發布、清除與就地改寫檔案的動作。
- WorkBee `--local-ipc`：預設關閉；僅供 macOS Seatbelt 沙箱（`workbee run`、`workbee acp`、`workbee mcp`）於本機測試時開啟 loopback TCP/UDP、可寫入目錄內的 Unix socket 與 PTY 操作，對外網路仍保持封鎖。macOS Seatbelt 限制請見[資料存放與隱私](#資料存放與隱私)。
- WorkBee 發布把關（`publishPr` 與 `syncBase`）：
  - 在 stage、commit、push 與建立或更新 PR 前，`publishPr` 會檢查受保護分支（禁止發布至 `main`、`master`、遠端預設分支或目標基準分支）、`scopePaths` 範圍、禁用與機密路徑（`.env`、`.db`/`.sqlite`、`.log`、`.pem`/`.key` 與內部工具資料夾）、無佔位詞／AI 署名／內部編號的英文 commit 與 PR 文字，以及在基準分支採用 Conventional Commits 時檢查格式。
  - 新增檔案會檢查快取與編輯器產物、巢狀 Git 儲存庫、可執行二進位檔、單檔 1 MiB 與單次 300 個新檔上限，並支援 `preview: true` 預檢與 `allowFiles` 例外豁免（禁用檔案與範圍外路徑不可豁免）。
  - `syncBase`（`merge`、`finish`、`abort`）會擷取並合併遠端基準分支至工作分支，遇到 `scopePaths` 以外的衝突時直接拒絕。
- WorkBee 謹慎模式：
  - 預設關閉；可透過 `--careful` 旗標（`workbee run`、`workbee acp`、`workbee mcp`）或在對話透過 `careful_mode`（`off`/`on`）選項（Studio 輸入框下方顯示為 `Careful mode`）開啟。
  - 工蜂必須先提交風險清單（`submitRiskList`，最多 50 項）才能改檔或執行非唯讀指令；以測試驗證的風險須由系統依實際執行紀錄確認該指令先失敗、未改動測試檔下通過，且在最後一次改檔後再次通過。
  - 呼叫 `publishPr` 前會由獨立的唯讀審查者審查（預設最多 3 輪退回或失敗、每輪上限 15 分鐘與 60 步）；遭退回或未完成審查時不執行 stage、commit 與 push。
  - 限制：每次驗證指令必須精準選到單一套件中的單一測試，且不可使用快取或略過結果；二進位、非 UTF-8、Git LFS 或 submodule 改動會被擋下；超過 `min(256 KiB, 40% context 上限)`（預設 200K token 視窗為 256 KiB）的改動不送審而直接拒絕發布；由 `make`、`just` 或 `go run` 間接啟動的 `git` 在指令列檢查階段看不到。

### 資源節流與共享快取

`honeycombd` 讓同一台電腦上的多個並行代理共用同一份資源，而不是每個代理各佔一份，把蜂群壓在單機的記憶體、CPU 與磁碟容量之內。這些行為全部由同一份機器層級預算約束：預算存在 `<data-dir>/settings.json`，可用 `hc resource budget` 讀取或調整，調整後不需重新啟動。

- 單一共享能力池、兩條接入路徑：整台電腦的每個上游 MCP 伺服器只由一個 `capbroker.Pool` 連線，閒置超過五分鐘（預設）就進入休眠；每個對話則透過自己那把權杖過濾過的虛擬 MCP 端點接入。這個端點預設以只綁迴路位址、連接埠由系統核配的 HTTP 監聽提供（`prefer-http-virtual-mcp` 預設開啟），代理因此不必啟動任何橋接程序；當預算關閉 HTTP，或代理在握手時表明不接受 HTTP 形式的 MCP 伺服器，就退回透過守護程序 socket 溝通的 stdio 橋接（`honeycombd mcp-cap`）。若某個隔離帳號自己的設定檔仍列著能力池已在執行的伺服器，該重複項目會被移除，代理不會再啟動一份相同的伺服器。
- 共享工具鏈快取與寫時複製依賴：在工作樹中執行的代理，會把 `GOCACHE`、`CARGO_TARGET_DIR` 以及 npm、pnpm、yarn、bun、pip、uv、ruff、mypy、Gradle 的快取全部指向 `<data-dir>/toolcache` 底下依儲存庫區分的一份快取，並以 `toolchain-jobs-per-agent` 的平行作業數編譯，而不是每個代理都吃滿所有核心。整個過程不會寫入你的家目錄或專案資料夾，`GOMODCACHE` 與 `CARGO_HOME` 也維持在你原本設定的位置。新的工作複本會以寫時複製（copy-on-write）取得 `node_modules` 與 `.venv`，不會真的複製任何一個位元組的依賴。
- WorkBee 跑在守護程序內、閒置代理自動釋放：在本機未安裝獨立 `workbee` 執行檔時，WorkBee 對話共用守護程序內同一個 broker，每個工蜂不再各開一個子行程；閒置逾時分三級（你開啟的對話十分鐘、子代理三十秒、單回合派工十秒）。當可用記憶體低於 `min-free-memory-ratio`（預設 15%）時，守護程序會釋放閒置最久的代理行程，每輪最多兩個，下一個訊息再從已保存的對話紀錄接續。
- 全域重型指令閘門：`hivework_verify_run` 及其背後的編譯與測試，都必須先取得守護程序層級的閘門槽位（`global-heavy-exec-slots`，預設 4 個），整群代理同時驗證時會排隊，而不是一起把核心吃滿；記憶體吃緊時只保留一個基本槽位。
- 唯讀任務不佔工作複本：派工時規劃為純讀取的蜂群任務，會直接在專案資料夾以唯讀方式執行，不建立 Git 工作樹與分支；子代理的乾淨工作複本在超過 `clean-worktree-ttl-seconds`（預設兩分鐘）後，只要沒有任何未提交、未追蹤、被忽略或未推送的內容，就會自動回收。
- 工具輸出上限與落盤檔：超過 `max-tool-result-bytes`（預設 32 KiB）的工具結果，只轉送開頭與結尾並附上截斷說明，完整內容寫入 `<data-dir>/tmp/cap-spill` 底下權限 `0600` 的檔案，代理仍可自行讀回。
- 整份資料目錄共用一個儲存治理器：所有可回收的類別都由同一個 `storagegov.Governor` 排程，包含工作樹、共享工具鏈快取、能力池溢寫資料夾、守護程序日誌（超過 8 MiB 輪替並保留三代，輪替後的世代超過 30 天即刪除）、閒置的銜接程式備份與暫存檔，每個類別各有軟性上限、硬性上限與保留下限。`hc storage status` 會報告每個類別目前佔用多少與上次回收時間，`hc storage gc` 預設只列出可回收的內容，要加上 `--apply` 才會真的刪除。這套機制沒有任何一段自己跑計時器：由資源治理器的定期巡檢推動，因此整份資料目錄只有一份排程。

`hc resource status` 會列出守護程序當下觀測到的狀態：代理行程數、內嵌 WorkBee 的對話數、能力池中的 MCP 伺服器、閘門佔用情況、可用記憶體與已回收的工作複本，並附上目前生效的預算。完整架構說明見 [docs/resource-architecture.md](./docs/resource-architecture.md)。

### 通知、主題、無障礙、更新與服務管理

- 系統通知與 Dock 數字：當代理完成回合、失敗或停下來等待你的回覆時，Studio 會發出系統通知並更新 Dock 未讀數字（你正在看該對話時不會重複通知）。點擊通知會直接開啟對應對話並標記為已讀。
- 鍵盤與螢幕閱讀器操作：視窗外框、側邊欄、檔案樹、設定、通知中心與設定精靈的所有控制項皆具備標籤、角色與鍵盤焦點。蜂巢圖與看板畫布內部的個別項目目前除外，詳見[已知限制](#已知限制)。
- 主題切換與匯入：內建四款主題（`midnight-plum-dark`、`daylight-honeycomb`、`honeycomb-contrast`、`paper-hive-light`），也支援匯入 VS Code 的 `*-color-theme.json`／`.jsonc` 檔案並即時熱切換。
- 語言套件：英文、繁體中文（`zh-TW`）、簡體中文（`zh-CN`）與日文（`ja`）以 declarative JSON 語言外掛（`apps/desktop/internal/i18n/plugins/<locale>/`）形式內建，設定頁會列出所有生效的語言套件，切換語言不需重新啟動。語言套件未翻譯的鍵會回退到英文。外部語言套件只需要 `manifest.json` 與 `messages.json`，不需改任何 Go 程式碼：放進 `<data-dir>/locales`（或由外掛以 `contributes.locales` 提供），再按設定頁的「Reload language packs」即可重新載入。
- 用量頁與計量：置中的用量頁在每個供應商標誌下列出它的配額視窗（session、weekly、monthly）；左下角的 dock 則保留上下文計量（含 prune 與 compact 標記）、每個供應商配額的計量條、工具捷徑與 Git 控制項（`Cmd/Ctrl+J` 展開抽屜）。
- 背景服務生命週期：結束 Studio 時會一併停止它啟動的 `honeycombd`（若仍有代理正在執行會先詢問確認）；如果是你手動啟動的 `honeycombd`，Studio 不會將它關閉。若 Studio 啟動的背景服務意外中斷，也會自動重新啟動。
- 使用者層級服務：`honeycombd service install`、`service status` 與 `service uninstall` 會安裝、回報與移除守護程序的使用者層級服務（macOS 為 launchd LaunchAgent，Linux 為 systemd user unit），讓守護程序在登入時就啟動，不必開著 Studio。`-pairing-address <host:port>` 只是顯示在配對碼旁邊、讓手機知道要連哪個外部位址的提示，不會因此把監聽位址移出迴路。
- 簽章更新：透過 macOS 打包發行的 Studio 會從 GitHub Releases 檢查更新，並在驗證簽章後才安裝；自動檢查與自動安裝皆可在設定中關閉。

## 資料存放與隱私

HoneyComb 預設將所有本機資料寫入 `~/.honeycomb`，包含 HiveWork 資料庫（`honeycomb.db`）、對話索引（`sessions.db`，一個以 FTS5 全文索引涵蓋對話標題與逐字紀錄的 SQLite 資料庫）、每個對話一個僅追加的 `.jsonl` 逐字紀錄（`sessions/`）、設定檔（`settings.json`、`studio.json`）、通知（`notifications.json`）、執行日誌（`logs/honeycombd.log`）、你自願安裝的 ACP 銜接程式（`tools/<agent-id>/<version>/`）、各代理新增帳號的隔離設定資料夾（`accounts/<id>/`，權限 `0700`）、對話工作複本（`worktrees/sessions/<sessionID>`）與 WorkBee 沙箱工具鏈快取（`cache/toolchains/<project>/`）。可使用 `-data-dir` 或環境變數 `HONEYCOMB_DATA_DIR` 更改路徑。這個資料夾只有你的帳號能開啟。

舊版守護程序寫出的資料目錄仍然會有 `sessions.json`。`honeycombd` 只會匯入一次到索引與逐字紀錄，並把原檔保留為 `sessions.json.bak`，讓資料目錄可以退回舊版；檔案損毀時會直接回報，不會默默覆蓋。逐字紀錄是訊息內容的真實來源，索引則是中繼資料的真實來源，因此任何對話的索引項目都能從它的逐字紀錄重建。

針對新增的代理帳號，HoneyComb 只負責建立並隔離該代理的設定資料夾，並在啟動帳號程序時移除會蓋過該資料夾的主機憑證環境變數；程式本身不會讀取、儲存或記錄帳號登入憑證。目前可以用這種方式同時執行兩個帳號的代理有六個：Claude Code（`CLAUDE_CONFIG_DIR`）、Codex（`CODEX_HOME`）、Pi（`PI_CODING_AGENT_DIR`）、Qwen Code（`QWEN_HOME`）、Kimi Code（`KIMI_CODE_HOME`）與 Cline（`CLINE_DIR`，任務資料放在 `CLINE_DATA_DIR`）。其他代理（包含 OpenCode）不支援以環境變數隔離帳號。oh-my-pi（`omp`）的設定目錄是 `PI_CONFIG_DIR`（預設 `.omp`），代理資料夾則是 `PI_CODING_AGENT_DIR`。

你輸入的 API 金鑰、存取權杖與 Bot 權杖會加密存放在 `credentials.enc`。開啟它的金鑰放在系統鑰匙圈；系統沒有鑰匙圈時，改放在只有你的帳號能讀取的檔案。舊版 `settings.json` 裡的金鑰會在第一次啟動時自動搬過去。除了 WorkBee，其他代理都拿不到這些金鑰。如果讀不到已存的金鑰，設定頁會說明原因，並讓你重新輸入。

WorkBee 的 `--local-ipc` 旗標預設關閉，且僅支援 macOS Seatbelt 沙箱（Linux 會拒絕並回傳不支援，Windows 仍禁止執行沙箱指令）。由於 macOS Seatbelt 的 `localhost` 規則涵蓋所有本機介面的位址，且連入規則無法限縮到 loopback，開啟 `--local-ipc` 後沙箱內的程序可連到本機任何 loopback 服務（若服務監聽 `0.0.0.0` 也無法排除同網段連線）。請僅在本機測試需要時才開啟。

遠端存取預設關閉。手機要連線的閘道只會在你在 Studio 設定（「Mobile Companion」）開啟，或以 `-addr <host:port>` 啟動背景服務時才監聽；它只綁定迴路位址，且每一個呼叫都必須驗證。`hc pair` 產生的一次性配對碼存活五分鐘；錯誤的配對碼會依來源網路位址（每個視窗 8 次）以及所有來源合計（256 次）節流；配對成功後換得高隨機性的裝置權杖，背景服務只把它以 SHA-256 雜湊形式存在 `<data-dir>/devices.json`。帶有外來 `Origin` 的請求一律拒絕，`hc revoke <device-id>` 會立刻終止配對並關閉該裝置已開啟的事件流與終端機流；已配對裝置只能呼叫封閉白名單內的方法：讀取專案、工作項目、對話、對話紀錄、通知、用量、蜂巢圖、Bot、提示詞政策預覽、派工配額與資源遙測；讀取登記在這台電腦上的專案檔案；由背景服務在某個已登記專案中為它啟動終端機，且只能操作那個終端機；開啟對話、以自己的名義送出純文字訊息、回答代理的詢問、停止它啟動的回合；以自身名義（`device:<id>`）回答 Bot 升級請求與 GenUI 決策卡；以及標記它顯示過的通知為已讀。其餘操作——重新命名或刪除對話、挑選代理選項、要求工作副本、寫入或刪除檔案、執行指令、建立或修改 Bot、修改提示詞設定／配額／資源預算／外掛／訂閱／配對／主題／帳號，或切換遠端監聽開關——都只留在本機 Unix socket。把這個迴路埠送上網路的那條隧道屬於你自己：HoneyComb 不會為此發出任何連線。

當 `honeycombd` 提供手機伴侶網頁包（`-web-dir <dir>`，或當 `<data-dir>/web` 內有 `index.html` 時使用該資料夾），這個網頁包是掛在同一個需驗證來源上的靜態站台，回應帶有 Content-Security-Policy（不允許行內或動態求值的腳本，`script-src 'self' 'wasm-unsafe-eval'`）、`Cache-Control: no-store` 與 `X-Content-Type-Options: nosniff`。

HoneyComb 不會收集或傳送任何遙測與使用統計資料。程式只在以下情況發起對外網路連線：

- 你設定的代理、模型供應商與 Bot：代理透過你自己的帳號連線各自服務；若設定 WorkBee 模型或 Discord／Telegram Bot，則連線至你指定的服務端點。
- 安裝 ACP 銜接程式：在你要求安裝缺少的銜接程式時，會呼叫本機 `npm` 執行 `npm install --prefix <data-dir>/tools/<agent-id>/<version> --no-audit --no-fund --loglevel=error --ignore-scripts`。沒有要求就不會安裝：缺少 `optIn: true` 的 `acp.install` 會被拒絕，而只要有任何一個套件不在允許清單上，`--ignore-scripts` 就會保留。
- 自動更新檢查：已簽章打包的 macOS Studio 啟用自動檢查時，每日會向 GitHub Releases（`smile-minecraft/HoneyComb`）查詢最新版本，不傳送任何使用者資訊。
- Pull Request 面板：檢視、建立、審查與合併 PR 時會執行你本機已安裝的 `git` 與 `gh` CLI。
- 內建瀏覽器面板：僅允許開啟 `http`、`https` 網址與 `about:blank` 頂層導覽（`window.open` 或新分頁連結會留在同一面板內開啟），並在非信任的系統 WebView 工作階段（`honeycomb-studio-browser`）中執行：無 Go 橋接介面、無法存取 App 內容、全面拒絕攝影機／麥克風／定位／通知權限，且全面阻擋檔案下載（改為提示使用「Open in system browser」開啟）。`file:`、`javascript:`、`data:` 等其他協定皆會擋下。按下「Clear data」僅會清除此面板獨立工作階段的 cookies、網站儲存空間與快取，不會影響其他程式或系統瀏覽器。

## 已知限制

- 平台實測範圍：互動式桌面端驗證僅於 macOS Apple Silicon（`darwin/arm64`）進行。Windows 與 Linux 目前僅提供 CLI 壓縮檔與未打包的 Studio 執行檔，沒有安裝程式；自動化測試會在 Windows 上實際執行 `honeycombd` 與 Studio 連線測試，但 Windows 與 Linux 的圖形介面皆尚未經過人工實機驗證。
- Windows 上的 WorkBee 與 `--local-ipc`：WorkBee 在 Windows 上會拒絕執行指令，因為系統沒有辦法讓它把指令限制在專案資料夾內並隔離網路。`--local-ipc` 僅支援 macOS Seatbelt，在 Linux 上會被拒絕。其他代理不受影響。
- 畫布無障礙限制：蜂巢圖與任務看板是以單一畫布繪製，畫布內部的個別任務格子與卡片尚無法以鍵盤或螢幕閱讀器逐一選取。
- Discord 與 Telegram Bot：兩者的適配器僅在本機 HTTP／WebSocket 協議替身測試過，尚未連線真實的 Discord 或 Telegram 線上服務驗證。

## 手機伴侶端（原始碼預覽）

`apps/mobile`（`honeycomb-companion`）目前僅提供原始碼預覽，沒有上架商店、沒有預先建置的手機安裝檔；已在 iOS Simulator（iPhone 17、iOS 27.2）上搭配真的 `honeycombd` 實際跑過配對、看對話、回答詢問、停止回合、瀏覽專案檔案與自動重連，但尚未在實體手機或 Android Emulator 上測試過。

手機端以一次性配對碼連線，可以即時查看對話、回答代理的詢問、停止進行中的回合，重新開啟時會自動連回同一台電腦。除了對話之外，它還包含：

- 四個分頁：`Bots` 列出這台電腦上的 Bot 與它們提出的升級請求，`Hive` 跟隨即時計畫蜂巢圖，`Agent` 操作各對話，`Usage` 顯示背景服務回報的供應商配額視窗。
- 專案工作區：以唯讀預覽檢視登記在這台電腦上的專案檔案，並在該專案開啟終端機。
- 決策卡：GenUI 決策卡會在手機上呈現，並以手機自身名義回答，背景服務因此把裝置身分記為行為者。
- 通知：手機對它顯示過的通知送出已讀確認，這也是清除手機未讀數字的方式。
- 版面與主題：手機使用滑出式抽屜，平板會在對話旁保留工作區，主題則取自背景服務的主題目錄。
- 瀏覽器版本：`bash scripts/build-companion-web.sh` 會把同一支伴侶端編譯成靜態 WebAssembly 網頁包，由 `honeycombd` 掛在需驗證的閘道來源上提供（`-web-dir <dir>`，或當 `<data-dir>/web` 內有 `index.html` 時使用該資料夾），因此手機直接連到背景服務位址就能配對並與代理對話，不需要第二台主機。

電腦端需自行執行以下步驟：

1. 使用本機迴路 TCP 監聽啟動背景服務：`honeycombd -addr 127.0.0.1:7727`
2. 透過你自己的 HTTPS 轉送工具（例如 `tailscale serve`）將該埠轉發出去。
3. 在電腦上執行 `hc pair` 產生一次性配對碼，於手機 app 輸入完成配對。

iOS 打包可執行 `bash scripts/package-companion-ios.sh --version <version>`，它會建置 Simulator 用的 `.app` 或已簽章的裝置 `.ipa`，驗證產物、圖示、內嵌描述檔與簽章，加上 `--upload` 後會把驗證過的 `.ipa` 送往 App Store Connect（TestFlight）。手機端的建置與執行方式請參閱 [apps/mobile/cmd/honeycomb-companion/README.md](./apps/mobile/cmd/honeycomb-companion/README.md)。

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

每個模組也都能停用工作區後獨立建置、vet 與測試：`bash scripts/verify.sh isolation` 會逐一檢查，單獨建置與執行 `workbee` 的步驟見 [workbee/README.md](./workbee/README.md)。

專案包含以下八支執行檔：

- `honeycomb-studio`：原生桌面工作台。
- `honeycomb-desktop`：無頭狀態與設定檢查工具（`--check`、`--headless`）。
- `honeycombd`：本機背景服務，負責 Unix socket JSON-RPC、ACP 代理對話、HiveWork、WorkBee、PTY 終端機、插件與 Bot 閘道。
- `hc`：控制面命令列工具（`start`、`status`、`work`、`notify`、`events`、`pair`、`revoke`、`plugin`、`theme`、`bot`、`mcp`、`skill`、`capability`、`prompt`、`dispatch`、`resource`、`storage`、`checkpoint`、`pr`、`session`、`version`）。`hc storage status` 與 `hc storage gc` 是儲存治理器的操作介面，`hc checkpoint` 為一次派工回報一筆進度檢查點，`hc pr watch` 讓一個對話自願在背景追蹤某個 pull request。
- `hivework`：可獨立建置的任務治理、驗證閘門、三層知識庫與評分卡 CLI 及 stdio MCP 伺服器。
- `workbee`：可獨立建置的沙箱工蜂與審查蜂 CLI（`run`、`acp`、`mcp`、`doctor`、`version`）；單獨建置與執行方式見 [workbee/README.md](./workbee/README.md)。
- `honeycomb-mobile`：行動端連線政策與無頭狀態檢查 CLI。
- `honeycomb-companion`：手機端伴侶 app，也支援桌機開發視窗與瀏覽器網頁包。

延伸閱讀與開發者文件：

- [命令列與原始碼建置參考（docs/cli.md）](./docs/cli.md)：完整列出八支執行檔旗標、macOS `.dmg` 打包步驟、手機伴侶網頁包與 iOS 打包、驗證腳本與發版自動化流程。
- [編排邊界（docs/orchestration.md）](./docs/orchestration.md)：誰決定工作放在哪裡與同時跑幾個、`disjointBatch` 與 `start_swarm_batch` 真正會拒絕什麼、派工配額、工作複本、合併列車與儲存回收。HoneyComb 沒有中央排程器。
- [資源節流與共享快取架構（docs/resource-architecture.md）](./docs/resource-architecture.md)：`honeycombd` 如何讓每份共享資源在單機只存在一份、各項節流與共享快取機制、儲存治理器、統一的設定控制平面與 `ade_*` 護欄，以及約束它們的預算。
- [貢獻規範與架構標準（CONTRIBUTING.md）](./CONTRIBUTING.md)：純 Go 單向依賴規則、測試與 UI 標準及提交流程。
- [發版更新日誌（CHANGELOG.md）](./CHANGELOG.md)：各版本的發布說明。
- [授權條款（MIT）](./LICENSE)

## 第三方字體

`HoneyComb Studio`（僅限 `apps/desktop`）內嵌拉丁子集的可變 TTF 字體：**Inter**（介面文字）與 **Fira Code**（程式碼、差異檢視與終端機），繁中、簡中、日文與 Emoji 則回退至作業系統原生字體。兩套字體皆採用 SIL Open Font License 1.1 授權：

- [Inter（SIL OFL 1.1）](./THIRD_PARTY_LICENSES/Inter-OFL.txt)
- [Fira Code（SIL OFL 1.1）](./THIRD_PARTY_LICENSES/FiraCode-OFL.txt)
