[English](./README.md) | [繁體中文](./README.zh-TW.md) | 简体中文 | [日本語](./README.ja.md)

# HoneyComb

HoneyComb 是一套本地优先的桌面编程工作区（**HoneyComb Studio**）与后台服务（`honeycombd`）。它把你电脑上已经安装的 CLI 编程代理——Claude Code、Codex、OpenCode、Pi、Antigravity、Gemini CLI 等——放进同一个原生窗口中，整合对话、任务看板、六边形进度图、文件与 Diff 查看器、终端、GitHub Pull Request，以及支持 iOS TestFlight 与网页版的移动端 Companion。

整个系统使用纯 Go 构建（无需 cgo），完全在本地运行；每个代理沿用你原有的账号、订阅和权限配置。

![HoneyComb Studio 对话视图，包含行内 Diff、文件树与代码预览](./docs/images/studio-conversation.png)

## HoneyComb 是什么（以及不是什么）

- **自带代理与订阅**：HoneyComb 不提供模型，也没有云端账号。每个代理都运行在你自家 CLI 已登录的账号、套餐与接口上。
- **不叠加重复的审批层**：代理能执行哪些操作、何时需要确认，完全由各代理自身的权限配置决定。Studio 只负责呈现代理发出的权限提示，并在需要你处理时推送通知。
- **本地优先、不外传使用遥测**：对话记录、配置、本地诊断指标与加密密钥都保存在本地硬盘（默认 `~/.honeycomb`），HoneyComb 不会向外部服务器回传任何使用遥测或统计数据。
- **独立工作副本不等于系统沙箱**：开启“独立工作副本”会为对话创建专属 Git worktree 和分支以隔离改动，但进程仍以你的系统用户权限运行。需要操作系统级沙箱边界时，请使用内置的 **WorkBee** 代理（支持 macOS Seatbelt / Linux 沙箱）。

## 安装方式

最新版本：**`0.3.1`**（`2027-01-01`），请前往 [GitHub Releases](https://github.com/smile-minecraft/HoneyComb/releases) 下载安装包或压缩包。

### macOS（Apple Silicon）

1. 从 [GitHub Releases](https://github.com/smile-minecraft/HoneyComb/releases) 下载 `HoneyComb_Studio_0.3.1_darwin_arm64.dmg`。
2. 打开磁盘镜像，将 **HoneyComb Studio.app** 拖入 **应用程序（Applications）**。
3. 应用已通过 Apple 签名与公证，内置 `honeycombd`、`hc`、`hivework` 与 `workbee`，并支持应用内签名自动更新（从 `0.1.0` 升级时需手动下载一次）。

### iOS Companion（TestFlight）与网页版

**HoneyComb Companion** 让 iPhone 或 iPad 与电脑配对，随时查看实时对话、回复代理提问与决策卡片、停止运行中的回合、浏览项目文件、使用终端，以及查看本地 Bot 与各供应商配额。

- **iOS TestFlight**：每次发布（`v*` tag）都会自动构建、签名并上传最新版本至 App Store Connect（TestFlight）。受邀加入 TestFlight 测试群组的用户可直接安装；尚未获得邀请时，可使用浏览器网页版或自行从源码构建。
- **浏览器网页版（WebAssembly）**：执行 `bash scripts/build-companion-web.sh`（默认输出至 `dist/companion-web`），再将该目录复制到 `<data-dir>/web`（`honeycombd` 启动时读取）并启用远程网关，或直接以 `honeycombd -addr 127.0.0.1:7727 -web-dir dist/companion-web` 启动，即可通过已认证的网关地址访问。
- **从源码构建（iOS / Android）**：使用 `mygo` 构建手机端或本地上传 TestFlight 的详细步骤，请参阅 [apps/mobile/cmd/honeycomb-companion/README.md](./apps/mobile/cmd/honeycomb-companion/README.md)。

### Windows 与 Linux

从 [GitHub Releases](https://github.com/smile-minecraft/HoneyComb/releases) 下载 `windows/amd64` 或 `linux/amd64` 压缩包，将 `honeycombd` 放在 `honeycomb-studio` 同目录或加入 `PATH`。目前暂未提供图形安装程序，使用前请查阅[已知限制](#已知限制)。

### 首次启动

1. 先在终端安装并登录至少一个受支持的编程代理 CLI。
2. 打开 **HoneyComb Studio**，两步引导向导会检查已就绪的代理、按需让你选择安装缺少的 ACP 连接器（npm 连接器需要 Node.js），选定项目目录即可开始对话。
3. 想先体验界面而不启动后台服务？运行 `honeycomb-studio -demo` 即可打开演示工作区。

## 核心功能

### 多代理与多账号管理

- **内置代理目录**：支持 Claude Code、Codex、OpenCode、Pi、Antigravity、Amp、oh-my-pi、OpenClaw、WorkBee，以及 Cline、Cursor Agent、Gemini CLI、Goose、Kimi Code、Kiro、Qwen Code 和任意自定义 stdio ACP 代理。
- **独立新建会话页**：新建会话时在专属页面选择项目、代理、隔离账号、模型与思考深度，系统会自动记住每个代理与账号的上次选项。
- **多账号隔离**：可在 **设置 → 代理与 ACP** 为 Claude Code、Codex、Pi、Qwen Code、Kimi Code 与 Cline 管理多套隔离账号，不触碰宿主用户目录。
- **独立工作副本**：按会话开关专属 Git worktree 与分支，右侧工作区面板自动跟随当前会话切换，删除会话时若存在未提交或未推送变更会先提示确认。

### 对话、附件与本地 Bot

- **交互式对话流**：实时流式展示回复、工具步骤、行内 Diff 与交互式 GenUI 卡片；支持编辑重试、在回合执行中插话引导（steer），以及 WorkBee 失败后从最近检查点断点续跑。
- **多类型附件**：支持粘贴、拖拽或选择最多 8 个文件（单张图片上限 3840 KiB，其他单文件上限 10 MiB，总计 20 MiB；超大 PNG/JPEG 截图自动缩放），涵盖图片、UTF-8 文本、PDF、Office 与压缩文件，全部本地处理。
- **原生本地 Bot**：在 **设置 → Bot** 创建带独立工作区和系统提示词的本地 Bot，可在 Studio 或手机端对话并直接处理升级审批请求。

### 可视化任务追踪：六边形进度图与任务看板

中间主区域可在 **对话**、**六边形进度图（Hex Map）**（实时显示计划依赖与 WorkBee 状态）和 **任务看板（Task Board）**（按状态列追踪，点击卡片在居中弹窗查看详情与验收标准）间切换。

![HoneyComb Studio 六边形进度图，展示任务状态与 WorkBee 运行状态](./docs/images/studio-hex-map.png)

![HoneyComb Studio 任务看板](./docs/images/studio-kanban.png)

### 右侧工作区面板

随时在对话旁展开或折叠开发工具面板：

- **文件、代码与 Diff**：带 Git 状态标记的项目文件树、只读代码查看器，以及支持 40+ 语言和配置格式语法高亮的分栏/统一 Diff。
- **隔离浏览器**：使用独立系统 WebView 打开 `http`/`https` 网页（支持手机/平板/桌面宽度预设与“清除数据”，禁用下载和敏感权限），并可在 **Docs** 下预览本地 Markdown 与 HTML。
- **原生终端**：完整的 xterm 兼容 PTY 终端（Windows 使用 ConPTY），支持 CJK 宽字符与 Emoji 对齐、系统输入法及滚动历史。
- **GitHub Pull Request**：调用本地 `git` 与 `gh` CLI 直接创建、查看、评审（Comment / Approve / Request changes）并合并 PR。

### 多代理调度与整机资源管控

- **代理派发与合并列车**：主代理可将任务并行派发给 WorkBee 或其他代理（自动拦截路径范围冲突，分池限流并发），并将就绪的 PR 排入同一目标分支的合并列车顺序合入。
- **统一资源预算**：`honeycombd` 在整机范围内共享 MCP 连接池、每仓库工具链缓存、写时复制（CoW）依赖目录、高负载命令闸门与统一存储回收器，避免并发代理拖慢电脑。

### 主题、字体、语言与通知

- **内置四种语言**：英语、繁体中文（`zh-TW`）、简体中文（`zh-CN`）与日语（`ja`）即时切换无需重启，并支持外部 JSON 语言包。
- **主题与排版**：内置四套主题并支持导入 VS Code 主题文件；设置页提供已安装字体搜索菜单及界面/Diff/终端实时预览，默认内置 Inter 与 Fira Code，支持窗口缩放（`Cmd/Ctrl` + `=` / `-` / `0`）。
- **用量仪表与提醒**：集中查看各供应商配额窗口（会话、每周、每月）与上下文占用，代理完成或等待回复时触发系统通知与 Dock 未读角标。

## 配对手机端

远程访问默认关闭。连接 **HoneyComb Companion**（iOS TestFlight 或网页版）只需三步：

1. 在 **设置 → Mobile Companion** 开启远程网关（或启动 `honeycombd -addr 127.0.0.1:7727`；若要同时提供网页版，请先将网页包放入 `<data-dir>/web` 再启动，或运行 `honeycombd -addr 127.0.0.1:7727 -web-dir dist/companion-web`）。
2. 通过你自行控制的 HTTPS 私有隧道（如 `tailscale serve`）暴露该本地回环端口。
3. 在 Studio 或终端执行 `hc pair` 生成 5 分钟一次性配对码，并在手机端输入完成配对。

已配对设备仅具备严格白名单权限：读取项目、会话、记录与文件、新建会话并发送纯文本消息、查询本地 Bot 并回复代理提问／Bot 升级请求／决策卡片、停止回合及使用限定目录终端；创建或修改 Bot、账号、密钥和系统配置全部留在本地。随时可用 `hc revoke <device-id>` 立即撤销设备。

## 隐私与安全

- **本地存储**：所有状态默认保存在 `~/.honeycomb`（可通过 `-data-dir` 或 `HONEYCOMB_DATA_DIR` 指定），仅限当前用户访问。
- **加密密钥**：API Key 与 Token 使用 AES-256-GCM 加密保存在 `credentials.enc` 中，主密钥存放在系统钥匙串内（在无钥匙串环境或指定 `-credential-key file` 时回退到仅限当前用户可读的本地密钥文件），不会泄露给第三方编程代理。
- **按需外网访问**：仅在你配置的模型/代理、主动确认安装的 ACP 连接器、macOS 可选的每日签名更新检查、本地 `git`/`gh` 命令以及浏览器面板访问网页时发起网络请求。
- **隔离浏览器会话**：无 Go 桥接、无法读取应用内容，默认阻止下载、非 HTTP 协议以及摄像头、麦克风、位置和通知权限。

## 已知限制

- **主要验证平台**：桌面交互测试目前仅覆盖 macOS Apple Silicon（`darwin/arm64`）。Windows 和 Linux 提供预编译程序并通过 CI 与 CLI 冒烟测试，但图形界面尚未经过人工实机测试。
- **Windows 上的 WorkBee**：由于 Windows 缺少对等的文件系统/网络沙箱能力，WorkBee 在 Windows 上会拒绝执行沙箱命令；其他编程代理不受影响。
- **画布无障碍**：六边形进度图与任务看板基于画布渲染，暂不支持逐个节点的键盘导航与读屏（Studio 其余界面均已支持）。
- **Discord 与 Telegram Bot**：适配器仅在本地协议模拟环境下完成测试，尚未连接真实云端服务验证。

## 从源码构建与进阶文档

需要 **Go 1.27.5+**（采用 `CGO_ENABLED=0` 构建）：

```sh
CGO_ENABLED=0 go build ./apps/desktop/cmd/honeycomb-studio
CGO_ENABLED=0 go build ./honeycomb/cmd/honeycombd
CGO_ENABLED=0 go build ./honeycomb/cmd/hc
./honeycomb-studio
```

更多技术与命令参考：

- [CLI 与打包参考](./docs/cli.md) — 全部 8 个二进制参数、用户级服务（`honeycombd service`）、macOS DMG 及 iOS TestFlight/Web 打包
- [多代理编排指南](./docs/orchestration.md) — 无冲突批量派发、并发配额、工作副本与 PR 合并列车
- [资源治理架构](./docs/resource-architecture.md) — 共享 MCP 池、工具链缓存、存储回收器与配置热重载
- [Mobile Companion 指南](./apps/mobile/cmd/honeycomb-companion/README.md) — 手机端构建、配对与 iOS TestFlight 配置
- [WorkBee 独立指南](./workbee/README.md) — 独立构建与运行 `workbee`
- [贡献与架构规范](./CONTRIBUTING.md) — 模块依赖规则、验证脚本与开发流程
- [更新日志](./CHANGELOG.md) | [安全政策](./SECURITY.md) | [许可证（MIT）](./LICENSE)

## 第三方字体许可

HoneyComb Studio 内嵌 **Inter** 与 **Fira Code** 的 Latin 子集可变 TTF 字体（CJK 与 Emoji 回退至操作系统字体），均采用 SIL Open Font License 1.1 许可：[Inter](./THIRD_PARTY_LICENSES/Inter-OFL.txt)、[Fira Code](./THIRD_PARTY_LICENSES/FiraCode-OFL.txt)。
