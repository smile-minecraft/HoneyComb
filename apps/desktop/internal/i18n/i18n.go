// Package i18n provides multi-language localization for HoneyComb Studio.
//
// Supported locales are English (en), Traditional Chinese (zh-TW), Simplified
// Chinese (zh-CN), and Japanese (ja). Every string is plain text without system
// emoji so the desktop zero-emoji invariant always holds.
package i18n

import (
	"fmt"
	"strings"
)

// Locale identifies a supported UI display language.
type Locale string

const (
	// LocaleEN is English (default).
	LocaleEN Locale = "en"
	// LocaleZhTW is Traditional Chinese (Taiwan).
	LocaleZhTW Locale = "zh-TW"
	// LocaleZhCN is Simplified Chinese.
	LocaleZhCN Locale = "zh-CN"
	// LocaleJA is Japanese.
	LocaleJA Locale = "ja"
)

// Option describes one selectable display language.
type Option struct {
	Code        Locale
	NativeLabel string
	EnglishName string
}

var supportedOptions = []Option{
	{Code: LocaleEN, NativeLabel: "English", EnglishName: "English"},
	{Code: LocaleZhTW, NativeLabel: "繁體中文", EnglishName: "Traditional Chinese"},
	{Code: LocaleZhCN, NativeLabel: "简体中文", EnglishName: "Simplified Chinese"},
	{Code: LocaleJA, NativeLabel: "日本語", EnglishName: "Japanese"},
}

// Supported returns every supported locale option in display order.
func Supported() []Option {
	out := make([]Option, len(supportedOptions))
	copy(out, supportedOptions)
	return out
}

// Normalize maps a raw locale code or alias onto a supported Locale, defaulting
// to English when empty or unknown.
func Normalize(raw string) Locale {
	clean := strings.ToLower(strings.TrimSpace(strings.ReplaceAll(raw, "_", "-")))
	switch clean {
	case "", "en", "en-us", "en-gb":
		return LocaleEN
	case "zh-tw", "zh-hant", "zh-hk", "zh-mo", "tw":
		return LocaleZhTW
	case "zh-cn", "zh-hans", "zh-sg", "zh", "cn":
		return LocaleZhCN
	case "ja", "ja-jp", "jp":
		return LocaleJA
	default:
		if strings.HasPrefix(clean, "zh-hant") || strings.HasPrefix(clean, "zh-tw") {
			return LocaleZhTW
		}
		if strings.HasPrefix(clean, "zh") {
			return LocaleZhCN
		}
		if strings.HasPrefix(clean, "ja") {
			return LocaleJA
		}
		return LocaleEN
	}
}

// IsValid reports whether raw names a supported locale explicitly.
func IsValid(raw string) bool {
	clean := strings.ToLower(strings.TrimSpace(strings.ReplaceAll(raw, "_", "-")))
	switch clean {
	case "en", "zh-tw", "zh-cn", "ja":
		return true
	default:
		return false
	}
}

// T translates an English UI phrase or key into locale. Unknown keys fall back
// to the input text so missing translations never render blank labels.
func T(locale Locale, key string) string {
	loc := Normalize(string(locale))
	if loc == LocaleEN {
		if en, ok := enOverrides[key]; ok {
			return en
		}
		return key
	}
	if table, ok := catalog[loc]; ok {
		if translated, ok := table[key]; ok && translated != "" {
			return translated
		}
	}
	if en, ok := enOverrides[key]; ok {
		return en
	}
	return key
}

// Tf formats a translated format string with args.
func Tf(locale Locale, key string, args ...any) string {
	return fmt.Sprintf(T(locale, key), args...)
}

var enOverrides = map[string]string{
	"action.coding":     "Writing code",
	"action.inspecting": "Inspecting",
	"action.thinking":   "Thinking",
	"action.running":    "Running checks",
	"action.blocked":    "Blocked",
	"action.idle":       "Idle",
	"action.lead":       "Coordinating",
}

var catalog = map[Locale]map[string]string{
	LocaleZhTW: {
		// Navigation & sidebar
		"Overview":                 "總覽",
		"Hex Map":                  "蜂巢狀態",
		"Task Board":               "任務看板",
		"Usage":                    "用量",
		"Sessions":                 "主代理會話",
		"Direct Messages":          "私訊",
		"Bot Direct Messages":      "機器人私訊",
		"Search or jump to":        "搜尋或快速前往",
		"Search bots":              "搜尋機器人",
		"New session":              "新會話",
		"No branch":                "無分支",
		"context":                  "上下文",
		"Show sidebar":             "顯示側邊欄",
		"Deck":                     "右側工作區",
		"Notifications":            "通知",
		"Mark all read":            "全部標為已讀",
		"Nothing new.":             "目前沒有新通知。",
		"Close":                    "關閉",
		"Show more":                "顯示更多",
		"Show less":                "收合",
		"Show more (%d)":           "顯示更多（%d）",
		"Notifications  %d unread": "通知  %d 則未讀",

		// Settings
		"Settings":                             "設定",
		"General":                              "一般",
		"Appearance":                           "外觀",
		"Agents":                               "代理",
		"Models & Keys":                        "模型與金鑰",
		"Integrations":                         "整合",
		"Language":                             "顯示語言",
		"Interface language":                   "介面語言",
		"Background service":                   "背景服務",
		"Data directory":                       "資料目錄",
		"Menu bar":                             "選單列",
		"Keep running in the menu bar":         "關閉視窗後保留於選單列執行",
		"Background run":                       "背景常駐",
		"Colour theme":                         "色彩主題",
		"Import VS Code theme":                 "匯入 VS Code 主題",
		"Import theme":                         "匯入主題",
		"Keep the amber accent on every theme": "在所有主題保留琥珀強調色",
		"Accent lock":                          "鎖定強調色",
		"Interface zoom":                       "介面縮放",
		"Zoom out":                             "縮小",
		"Zoom in":                              "放大",
		"Reset":                                "重設",
		"Typography":                           "字型",
		"Interface text":                       "介面文字",
		"Code and diff":                        "程式碼與差異",
		"Terminal":                             "終端機",
		"Smaller":                              "較小",
		"Larger":                               "較大",
		"Apply":                                "套用",
		"WorkBee model":                        "WorkBee 模型",
		"Discover models":                      "偵測模型",
		"No model selected yet":                "尚未選擇模型",
		"Subscriptions":                        "訂閱方案",
		"Save subscription":                    "儲存訂閱",
		"Subscription document":                "訂閱設定檔",
		"Import document":                      "匯入設定檔",
		"API Keys":                             "API 金鑰",
		"Save API key":                         "儲存 API 金鑰",
		"Updates":                              "更新",

		// Command palette
		"Command palette":                      "指令面板",
		"Type a command, a session or a theme": "輸入指令、會話或主題",
		"No matching commands":                 "找不到符合的指令",
		"Up/Down to move":                      "上下鍵移動",
		"Enter to run":                         "Enter 執行",
		"Esc to close":                         "Esc 關閉",

		// Deck
		"Files":          "檔案",
		"Editor":         "編輯器",
		"Diff":           "差異",
		"Browser":        "預覽",
		"Pull request":   "拉取請求",
		"Open a surface": "開啟工作面板",

		// Conversation & Plans
		"Plan":                  "計畫",
		"Active plan":           "目前計畫",
		"Subtasks":              "子任務",
		"Run plan":              "主代理接手並派發",
		"Dispatching...":        "派發子任務中...",
		"Lead orchestrating":    "主代理推進中",
		"All tasks completed":   "計畫已完成",
		"View in Hex Map":       "開啟蜂巢狀態",
		"Open":                  "待辦",
		"In progress":           "進行中",
		"In review":             "審查中",
		"Blocked":               "已阻塞",
		"Done":                  "已完成",
		"Unassigned":            "未指派",
		"%d / %d done":          "%d / %d 已完成",
		"%d running":            "%d 執行中",
		"Send":                  "送出",
		"Stop":                  "停止",
		"Ask or plan a task...": "輸入指令或請代理建立計畫...",
		"Show more tasks (%d)":  "顯示更多子任務（%d）",
		"Show fewer tasks":      "收合子任務",

		// Honeycomb / Hex Map
		"No active agents":  "目前沒有執行中的代理",
		"Risk":              "風險",
		"Token Cost":        "用量成本",
		"Critical Path":     "關鍵路徑",
		"No plan tiles yet": "尚未有計畫任務格",
		"Each task of a plan becomes a tile on this map.": "計畫底下的每個子任務會成為一個蜂巢格。",
		"Start a session and ask for a plan.":             "開啟會話並請代理建立計畫。",
		"Role":                                            "角色",
		"Task":                                            "任務",
		"Step":                                            "目前動作",
		"State":                                           "狀態",
		"Elapsed":                                         "耗時",
		"Model":                                           "模型",
		"Context":                                         "上下文",
		"Steps":                                           "步數",
		"Action":                                          "動作",
		"Status":                                          "狀態",
		"Owner":                                           "負責人",
		"Progress":                                        "進度",
		"Lead":                                            "主代理",
		"action.coding":                                   "撰寫程式碼中",
		"action.inspecting":                               "檢視與審查中",
		"action.thinking":                                 "思考規劃中",
		"action.running":                                  "執行測試中",
		"action.blocked":                                  "等待處理",
		"action.idle":                                     "待命中",
		"action.lead":                                     "統籌派發中",

		// Usage page
		"Session":           "工作階段（5 小時）",
		"Daily":             "每日額度",
		"Weekly":            "每週額度",
		"Monthly":           "每月額度",
		"Task budget":       "任務預算",
		"left":              "剩餘",
		"resets now":        "即將重設",
		"Context window":    "上下文視窗",
		"No usage data yet": "目前尚無用量資料",
		"Usage windows appear once a session or subscription reports quota.": "當會話或訂閱回報額度後，各窗口用量會顯示於此。",
		"Open Usage":                  "開啟用量頁",
		"Prune":                       "清理門檻",
		"Compact":                     "壓縮門檻",
		"Monthly subscription window": "月訂閱方案窗口",
		"Refresh":                     "重新整理",
	},
	LocaleZhCN: {
		// Navigation & sidebar
		"Overview":                 "总览",
		"Hex Map":                  "蜂巢状态",
		"Task Board":               "任务看板",
		"Usage":                    "用量",
		"Sessions":                 "主代理会话",
		"Direct Messages":          "私信",
		"Bot Direct Messages":      "机器人私信",
		"Search or jump to":        "搜索或快速跳转",
		"Search bots":              "搜索机器人",
		"New session":              "新会话",
		"No branch":                "无分支",
		"context":                  "上下文",
		"Show sidebar":             "显示侧边栏",
		"Deck":                     "右侧工作区",
		"Notifications":            "通知",
		"Mark all read":            "全部标为已读",
		"Nothing new.":             "暂无新通知。",
		"Close":                    "关闭",
		"Show more":                "显示更多",
		"Show less":                "收起",
		"Show more (%d)":           "显示更多（%d）",
		"Notifications  %d unread": "通知  %d 条未读",

		// Settings
		"Settings":                             "设置",
		"General":                              "常规",
		"Appearance":                           "外观",
		"Agents":                               "代理",
		"Models & Keys":                        "模型与密钥",
		"Integrations":                         "集成",
		"Language":                             "显示语言",
		"Interface language":                   "界面语言",
		"Background service":                   "后台服务",
		"Data directory":                       "数据目录",
		"Menu bar":                             "菜单栏",
		"Keep running in the menu bar":         "关闭窗口后保留在菜单栏运行",
		"Background run":                       "后台常驻",
		"Colour theme":                         "配色主题",
		"Import VS Code theme":                 "导入 VS Code 主题",
		"Import theme":                         "导入主题",
		"Keep the amber accent on every theme": "在所有主题保留琥珀强调色",
		"Accent lock":                          "锁定强调色",
		"Interface zoom":                       "界面缩放",
		"Zoom out":                             "缩小",
		"Zoom in":                              "放大",
		"Reset":                                "重置",
		"Typography":                           "字体",
		"Interface text":                       "界面文字",
		"Code and diff":                        "代码与差异",
		"Terminal":                             "终端",
		"Smaller":                              "较小",
		"Larger":                               "较大",
		"Apply":                                "应用",
		"WorkBee model":                        "WorkBee 模型",
		"Discover models":                      "发现模型",
		"No model selected yet":                "尚未选择模型",
		"Subscriptions":                        "订阅方案",
		"Save subscription":                    "保存订阅",
		"Subscription document":                "订阅配置文档",
		"Import document":                      "导入文档",
		"API Keys":                             "API 密钥",
		"Save API key":                         "保存 API 密钥",
		"Updates":                              "更新",

		// Command palette
		"Command palette":                      "命令面板",
		"Type a command, a session or a theme": "输入命令、会话或主题",
		"No matching commands":                 "没有匹配的命令",
		"Up/Down to move":                      "上下键移动",
		"Enter to run":                         "Enter 执行",
		"Esc to close":                         "Esc 关闭",

		// Deck
		"Files":          "文件",
		"Editor":         "编辑器",
		"Diff":           "差异",
		"Browser":        "预览",
		"Pull request":   "拉取请求",
		"Open a surface": "打开工作面板",

		// Conversation & Plans
		"Plan":                  "计划",
		"Active plan":           "当前计划",
		"Subtasks":              "子任务",
		"Run plan":              "主代理接手并派发",
		"Dispatching...":        "派发子任务中...",
		"Lead orchestrating":    "主代理推进中",
		"All tasks completed":   "计划已完成",
		"View in Hex Map":       "在蜂巢查看",
		"Open":                  "待办",
		"In progress":           "进行中",
		"In review":             "审查中",
		"Blocked":               "已阻塞",
		"Done":                  "已完成",
		"Unassigned":            "未指派",
		"%d / %d done":          "%d / %d 已完成",
		"%d running":            "%d 运行中",
		"Send":                  "发送",
		"Stop":                  "停止",
		"Ask or plan a task...": "输入指令或让代理创建计划...",
		"Show more tasks (%d)":  "显示更多子任务（%d）",
		"Show fewer tasks":      "收起子任务",

		// Honeycomb / Hex Map
		"No active agents":  "当前没有运行中的代理",
		"Risk":              "风险",
		"Token Cost":        "用量成本",
		"Critical Path":     "关键路径",
		"No plan tiles yet": "暂无计划任务格",
		"Each task of a plan becomes a tile on this map.": "计划下的每个子任务都会成为一个蜂巢格。",
		"Start a session and ask for a plan.":             "开始会话并让代理创建计划。",
		"Role":                                            "角色",
		"Task":                                            "任务",
		"Step":                                            "当前动作",
		"State":                                           "状态",
		"Elapsed":                                         "耗时",
		"Model":                                           "模型",
		"Context":                                         "上下文",
		"Steps":                                           "步数",
		"Action":                                          "动作",
		"Status":                                          "状态",
		"Owner":                                           "负责人",
		"Progress":                                        "进度",
		"Lead":                                            "主代理",
		"action.coding":                                   "编写代码中",
		"action.inspecting":                               "检视审查中",
		"action.thinking":                                 "思考规划中",
		"action.running":                                  "运行检查中",
		"action.blocked":                                  "等待处理",
		"action.idle":                                     "待命中",
		"action.lead":                                     "统筹派发中",

		// Usage page
		"Session":           "会话（5 小时）",
		"Daily":             "每日额度",
		"Weekly":            "每周额度",
		"Monthly":           "每月额度",
		"Task budget":       "任务预算",
		"left":              "剩余",
		"resets now":        "即将重置",
		"Context window":    "上下文窗口",
		"No usage data yet": "暂无用量数据",
		"Usage windows appear once a session or subscription reports quota.": "当会话或订阅上报额度后，各窗口用量会显示在此。",
		"Open Usage":                  "打开用量页",
		"Prune":                       "清理阈值",
		"Compact":                     "压缩阈值",
		"Monthly subscription window": "月订阅方案窗口",
		"Refresh":                     "刷新",
	},
	LocaleJA: {
		// Navigation & sidebar
		"Overview":                 "概要",
		"Hex Map":                  "ハニカム状態",
		"Task Board":               "タスクボード",
		"Usage":                    "使用量",
		"Sessions":                 "セッション",
		"Direct Messages":          "ダイレクトメッセージ",
		"Bot Direct Messages":      "ボットメッセージ",
		"Search or jump to":        "検索または移動",
		"Search bots":              "ボットを検索",
		"New session":              "新規セッション",
		"No branch":                "ブランチなし",
		"context":                  "コンテキスト",
		"Show sidebar":             "サイドバーを表示",
		"Deck":                     "ワークスペース",
		"Notifications":            "通知",
		"Mark all read":            "すべて既読",
		"Nothing new.":             "新しい通知はありません。",
		"Close":                    "閉じる",
		"Show more":                "もっと見る",
		"Show less":                "折りたたむ",
		"Show more (%d)":           "もっと見る (%d)",
		"Notifications  %d unread": "通知  %d 件未読",

		// Settings
		"Settings":                             "設定",
		"General":                              "一般",
		"Appearance":                           "外観",
		"Agents":                               "エージェント",
		"Models & Keys":                        "モデルとキー",
		"Integrations":                         "連携",
		"Language":                             "表示言語",
		"Interface language":                   "インターフェース言語",
		"Background service":                   "バックグラウンドサービス",
		"Data directory":                       "データディレクトリ",
		"Menu bar":                             "メニューバー",
		"Keep running in the menu bar":         "ウィンドウを閉じてもメニューバーで常駐する",
		"Background run":                       "バックグラウンド実行",
		"Colour theme":                         "カラーテーマ",
		"Import VS Code theme":                 "VS Code テーマをインポート",
		"Import theme":                         "テーマをインポート",
		"Keep the amber accent on every theme": "すべてのテーマでアンバーアクセントを維持",
		"Accent lock":                          "アクセント固定",
		"Interface zoom":                       "インターフェース拡大率",
		"Zoom out":                             "縮小",
		"Zoom in":                              "拡大",
		"Reset":                                "リセット",
		"Typography":                           "フォント",
		"Interface text":                       "UI テキスト",
		"Code and diff":                        "コードと差分",
		"Terminal":                             "ターミナル",
		"Smaller":                              "小さく",
		"Larger":                               "大きく",
		"Apply":                                "適用",
		"WorkBee model":                        "WorkBee モデル",
		"Discover models":                      "モデルを検出",
		"No model selected yet":                "モデル未選択",
		"Subscriptions":                        "サブスクリプション",
		"Save subscription":                    "サブスクリプションを保存",
		"Subscription document":                "サブスクリプション設定",
		"Import document":                      "設定をインポート",
		"API Keys":                             "API キー",
		"Save API key":                         "API キーを保存",
		"Updates":                              "アップデート",

		// Command palette
		"Command palette":                      "コマンドパレット",
		"Type a command, a session or a theme": "コマンド、セッション、テーマを入力",
		"No matching commands":                 "一致するコマンドがありません",
		"Up/Down to move":                      "上下キーで移動",
		"Enter to run":                         "Enter で実行",
		"Esc to close":                         "Esc で閉じる",

		// Deck
		"Files":          "ファイル",
		"Editor":         "エディタ",
		"Diff":           "差分",
		"Browser":        "プレビュー",
		"Pull request":   "プルリクエスト",
		"Open a surface": "パネルを開く",

		// Conversation & Plans
		"Plan":                  "プラン",
		"Active plan":           "アクティブプラン",
		"Subtasks":              "サブタスク",
		"Run plan":              "プランを開始・自動配分",
		"Dispatching...":        "サブタスクを配分中...",
		"Lead orchestrating":    "リードエージェント進行中",
		"All tasks completed":   "すべてのタスクが完了",
		"View in Hex Map":       "ハニカムで表示",
		"Open":                  "未着手",
		"In progress":           "進行中",
		"In review":             "レビュー中",
		"Blocked":               "ブロック中",
		"Done":                  "完了",
		"Unassigned":            "未割り当て",
		"%d / %d done":          "%d / %d 完了",
		"%d running":            "%d 実行中",
		"Send":                  "送信",
		"Stop":                  "停止",
		"Ask or plan a task...": "指示を入力するかプランを作成...",
		"Show more tasks (%d)":  "さらにサブタスクを表示 (%d)",
		"Show fewer tasks":      "サブタスクを折りたたむ",

		// Honeycomb / Hex Map
		"No active agents":  "稼働中のエージェントはありません",
		"Risk":              "リスク",
		"Token Cost":        "トークンコスト",
		"Critical Path":     "クリティカルパス",
		"No plan tiles yet": "プランタイルがありません",
		"Each task of a plan becomes a tile on this map.": "プランの各サブタスクがこのハニカムに配置されます。",
		"Start a session and ask for a plan.":             "セッションを開始してプランを作成してください。",
		"Role":                                            "役割",
		"Task":                                            "タスク",
		"Step":                                            "現在のステップ",
		"State":                                           "状態",
		"Elapsed":                                         "経過時間",
		"Model":                                           "モデル",
		"Context":                                         "コンテキスト",
		"Steps":                                           "ステップ",
		"Action":                                          "動作",
		"Status":                                          "状態",
		"Owner":                                           "担当",
		"Progress":                                        "進捗",
		"Lead":                                            "リード",
		"action.coding":                                   "コーディング中",
		"action.inspecting":                               "レビュー・調査中",
		"action.thinking":                                 "設計・思考中",
		"action.running":                                  "チェック実行中",
		"action.blocked":                                  "待機・ブロック中",
		"action.idle":                                     "待機中",
		"action.lead":                                     "進行管理中",

		// Usage page
		"Session":           "セッション（5 時間）",
		"Daily":             "日次枠",
		"Weekly":            "週次枠",
		"Monthly":           "月次枠",
		"Task budget":       "タスク予算",
		"left":              "残り",
		"resets now":        "まもなくリセット",
		"Context window":    "コンテキスト枠",
		"No usage data yet": "使用量データはまだありません",
		"Usage windows appear once a session or subscription reports quota.": "セッションまたはサブスクリプションのクォータが報告されると表示されます。",
		"Open Usage":                  "使用量を開く",
		"Prune":                       "整理ライン",
		"Compact":                     "圧縮ライン",
		"Monthly subscription window": "月額サブスクリプション枠",
		"Refresh":                     "更新",
	},
}
