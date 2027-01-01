[English](./README.md) | [繁體中文](./README.zh-TW.md) | [简体中文](./README.zh-CN.md) | 日本語

# HoneyComb

HoneyComb は、ローカルファーストなデスクトップ開発ワークスペース（**HoneyComb Studio**）と常駐サービス（`honeycombd`）です。手元にインストール済みの CLI コーディングエージェント（Claude Code、Codex、OpenCode、Pi、Antigravity、Gemini CLI など）を 1 つのネイティブウィンドウにまとめ、会話、タスクボード、六角形進捗マップ、ファイル・差分ビューア、ターミナル、GitHub Pull Request、さらに iOS TestFlight・Web 対応のモバイルコンパニオンを統合します。

cgo を使わない純粋な Go で動作し、すべてお使いのマシン上で完結します。各エージェントのアカウント、サブスクリプション、権限設定はそのまま引き継がれます。

![インライン差分・ファイルツリー・コードプレビューを備えた HoneyComb Studio の会話画面](./docs/images/studio-conversation.png)

## HoneyComb がやること・やらないこと

- **既存のエージェントと契約をそのまま利用**：独自のモデルやクラウドアカウントは含みません。各エージェントは自身の CLI でサインイン済みのアカウント・プラン・エンドポイントで動作します。
- **二重の承認レイヤーを作らない**：エージェントが何を実行し、いつ確認を求めるかは各エージェント自身の権限設定に従います。Studio は権限プロンプトの表示と通知のみを担います。
- **ローカルファースト・外部テレメトリなし**：会話ログ、設定、ローカル診断指標、暗号化済みキーはお使いのマシン（既定では `~/.honeycomb`）に保存され、利用状況テレメトリや解析データが外部サーバーへ送信されることはありません。
- **専用ワーキングコピーは OS サンドボックスではない**：「専用ワーキングコピー」は会話ごとに独立した Git worktree とブランチを作成して作業を整理しますが、ユーザー権限で動作します。OS レベルの隔離が必要な場合は内蔵の **WorkBee** エージェント（macOS Seatbelt / Linux サンドボックス）を利用してください。

## インストール

最新リリース：**`0.3.1`**（`2027-01-01`）。インストーラーとアーカイブは [GitHub Releases](https://github.com/smile-minecraft/HoneyComb/releases) からダウンロードできます。

### macOS（Apple Silicon）

1. [GitHub Releases](https://github.com/smile-minecraft/HoneyComb/releases) から `HoneyComb_Studio_0.3.1_darwin_arm64.dmg` をダウンロードします。
2. ディスクイメージを開き、**HoneyComb Studio.app** を **アプリケーション（Applications）** へドラッグします。
3. Apple の署名および公証済みで、`honeycombd`・`hc`・`hivework`・`workbee` を同梱しています。アプリ内からの署名付きアップデートに対応しています（`0.1.0` からの更新のみ手動ダウンロードが必要です）。

### iOS Companion（TestFlight）と Web 版

**HoneyComb Companion** を PC とペアリングすると、iPhone や iPad からリアルタイム会話の閲覧、質問や意思決定カードへの回答、実行中ターンの停止、プロジェクトファイル閲覧、ターミナル操作、ローカル Bot と利用枠の確認が行えます。

- **iOS TestFlight**：リリースごと（`v*` タグ）に署名済みビルドが App Store Connect（TestFlight）へ自動アップロードされます。TestFlight テストグループに招待されたユーザーは直接インストールできます。招待をお持ちでない場合は、ブラウザ版またはソースからのビルドをご利用ください。
- **ブラウザ版（WebAssembly）**：`bash scripts/build-companion-web.sh`（出力先は既定で `dist/companion-web`）を実行し、そのディレクトリを `<data-dir>/web` へ配置（デーモン起動時に読み込み）してリモートゲートウェイを有効化するか、`honeycombd -addr 127.0.0.1:7727 -web-dir dist/companion-web` で起動すると、認証済みゲートウェイ URL から利用できます。
- **ソースからのビルド（iOS / Android）**：`mygo` を使った端末向けビルドや手動 TestFlight アップロードは [apps/mobile/cmd/honeycomb-companion/README.md](./apps/mobile/cmd/honeycomb-companion/README.md) を参照してください。

### Windows / Linux

[GitHub Releases](https://github.com/smile-minecraft/HoneyComb/releases) から `windows/amd64` または `linux/amd64` のアーカイブを取得し、`honeycombd` を `honeycomb-studio` と同じ場所か `PATH` に配置してください。グラフィカルインストーラーは未提供です。詳細は[既知の制限](#既知の制限)をご確認ください。

### 初回起動

1. あらかじめ対応するコーディングエージェント CLI を 1 つ以上インストールし、ターミナルでサインインしておきます。
2. **HoneyComb Studio** を起動すると、2 ステップのセットアップウィザードが利用可能なエージェントを確認し、不足している ACP コネクタを任意でインストール（npm コネクタには Node.js が必要）してプロジェクトを開きます。
3. バックグラウンドサービスを起動せずに UI だけ試す場合は `honeycomb-studio -demo` を実行してください。

## 主な機能

### 複数エージェントとマルチアカウント

- **内蔵エージェントカタログ**：Claude Code、Codex、OpenCode、Pi、Antigravity、Amp、oh-my-pi、OpenClaw、WorkBee、Cline、Cursor Agent、Gemini CLI、Goose、Kimi Code、Kiro、Qwen Code、および任意の stdio ACP エージェントに対応します。
- **すっきりした新規セッション画面**：プロジェクト、エージェント、隔離アカウント、モデル、推論強度を専用ページで選択でき、エージェント・アカウントごとの前回設定を記憶します。
- **マルチアカウント隔離**：**設定 → エージェントと ACP** から Claude Code、Codex、Pi、Qwen Code、Kimi Code、Cline の独立アカウントを管理でき、ホームディレクトリの設定を汚しません。
- **会話ごとの専用ワーキングコピー**：会話単位で専用の Git worktree とブランチを切り替えられ、右側のワークスペースパネルも自動追従します。未コミット変更がある会話を削除する際は確認が表示されます。

### 会話・添付ファイル・ローカル Bot

- **対話型トランスクリプト**：応答・ツール実行・インライン差分・GenUI カードをリアルタイム表示。メッセージの編集と再実行、実行中ターンの途中誘導（steer）、WorkBee 失敗時のチェックポイント再開に対応します。
- **多様なファイル添付**：1 メッセージあたり最大 8 ファイル（画像は各 3840 KiB まで、その他ファイルは各 10 MiB まで、合計 20 MiB まで；大きな PNG/JPEG スクリーンショットは自動縮小）を貼り付け・ドラッグ＆ドロップ・選択でローカル添付できます（画像、UTF-8 テキスト、PDF、Office、アーカイブ対応）。
- **ローカル Bot**：**設定 → Bot** から独自のワークスペースとプロンプトを持つ Bot を作成し、Studio やモバイルから会話・エスカレーション対応を行えます。

### 視覚的なタスク管理：六角形マップとタスクボード

中央ステージは **会話**、**六角形マップ（Hex Map）**（計画グラフと WorkBee 稼働状況）、**タスクボード（Task Board）**（ステータス列と中央詳細カード）を切り替えられます。

![タスク状態と WorkBee ワーカーを表示する HoneyComb Studio の六角形マップ](./docs/images/studio-hex-map.png)

![HoneyComb Studio のカンバンタスクボード](./docs/images/studio-kanban.png)

### 右側ワークスペースデッキ

会話の横に必要な開発パネルを開閉できます：

- **ファイル・エディタ・差分**：Git ステータス付きファイルツリー、読み取り専用コードビューア、40 以上の言語・設定形式に対応した分割／統合差分ビューア。
- **隔離ブラウザ**：OS の独立 WebView で `http`/`https` ページを表示（モバイル／タブレット／デスクトップ幅切替、データ消去、ダウンロードと各種権限を遮断）。**Docs** からプロジェクト内の Markdown / HTML もプレビューできます。
- **ネイティブターミナル**：プロジェクトまたはワーキングコピーで動く xterm 互換 PTY（Windows は ConPTY）。CJK 全角文字・絵文字・IME 変換・スクロールバックに対応します。
- **GitHub Pull Request**：ローカルの `git` と `gh` CLI を使い、PR の作成・確認・レビュー（Comment / Approve / Request changes）・マージをアプリ内で完結できます。

### マルチエージェント連携とリソース制御

- **エージェント間ディスパッチとマージトレイン**：親エージェントが WorkBee や他エージェントへ並列タスクを委譲でき（スコープ競合チェックと独立プール制限付き）、準備できた PR をベースブランチごとのマージトレインで順次マージします。
- **マシン全体で 1 つのリソース予算**：`honeycombd` が共有 MCP プール、リポジトリ別ツールチェーンキャッシュ、コピーオンライト依存関係、重いコマンドの同時実行ゲート、統合ストレージ管理を一元制御します。

### テーマ・フォント・言語・通知

- **4 言語を標準搭載**：英語、繁体字中国語（`zh-TW`）、簡体字中国語（`zh-CN`）、日本語（`ja`）を再起動なしで切り替え可能。外部 JSON 言語パックにも対応します。
- **テーマとタイポグラフィ**：4 つの内蔵テーマに加え VS Code テーマを取り込み可能。インストール済みフォントの検索メニューと UI／差分／ターミナルのライブプレビュー、内蔵 Inter / Fira Code、画面ズーム（`Cmd/Ctrl` + `=` / `-` / `0`）を備えます。
- **使用量メーターと通知**：各プロバイダの利用枠（セッション・週間・月間）とコンテキスト使用量を確認でき、応答完了や確認待ち時にシステム通知と Dock バッジで知らせます。

## モバイル端末のペアリング

リモートアクセスは既定で無効です。**HoneyComb Companion**（iOS TestFlight または Web 版）を接続するには：

1. **設定 → Mobile Companion** を有効にする（または `honeycombd -addr 127.0.0.1:7727` を起動。ブラウザ版を配信する場合は起動前に `<data-dir>/web` へ配置するか `honeycombd -addr 127.0.0.1:7727 -web-dir dist/companion-web` を実行します）。
2. `tailscale serve` など管理下のプライベート HTTPS トンネルでループバックポートを公開します。
3. Studio または `hc pair` で 5 分間有効なワンタイムコードを発行し、モバイルアプリに入力します。

ペアリング済み端末は厳格な許可リストに制限されます（プロジェクト・セッション・履歴・ファイルの閲覧、セッション開始とプレーンテキスト送信、ローカル Bot の照会と質問・Bot エスカレーション・意思決定カードへの応答、ターン停止、対象プロジェクトのターミナル操作）。Bot の作成・変更、設定、アカウント、キー管理はローカル専用です。`hc revoke <device-id>` でいつでも即時失効できます。

## プライバシーとセキュリティ

- **ローカル保存**：すべてのデータは `~/.honeycomb`（`-data-dir` または `HONEYCOMB_DATA_DIR` で変更可能）にユーザー専用権限で保存されます。
- **暗号化された認証情報**：API キーやトークンは OS キーチェーン管理の鍵（キーチェーンがない環境や `-credential-key file` 指定時は本人のみ読取可能なローカル鍵ファイルにフォールバック）で AES-256-GCM 暗号化（`credentials.enc`）され、サードパーティのコーディングエージェントへ渡されません。
- **明示的なネットワーク通信**：外部通信は設定したプロバイダ／エージェント、手動で許可した ACP コネクタ導入、macOS の任意の日次署名付き更新チェック、ローカル `git`/`gh` 操作、およびブラウザパネルで開いた URL のみです。
- **隔離されたブラウザ**：Go ブリッジやアプリ内部へのアクセスを持たず、ダウンロード、非 HTTP スキーム、カメラ・マイク・位置情報・通知の権限をすべて拒否します。

## 既知の制限

- **主な実機検証環境**：デスクトップ UI の対話テストは macOS Apple Silicon（`darwin/arm64`）のみ実施しています。Windows と Linux はバイナリ提供と CI / CLI スモークテストを通過していますが、GUI の手動検証は未実施です。
- **Windows での WorkBee**：Windows には同等のファイルシステム／ネットワークサンドボックスがないため、WorkBee はコマンド実行を拒否します（他のエージェントは通常通り動作します）。
- **キャンバスのアクセシビリティ**：六角形マップとタスクボード内部の個別ノードは、キーボードやスクリーンリーダーでの個別移動に未対応です（その他の Studio UI は対応済み）。
- **Discord / Telegram Bot**：各アダプタはローカルのプロトコルモック環境でのみ検証されており、本番クラウドサービスでの実機検証は未実施です。

## ソースからのビルドと詳細ドキュメント

**Go 1.27.5 以上**が必要です（`CGO_ENABLED=0` でビルド）：

```sh
CGO_ENABLED=0 go build ./apps/desktop/cmd/honeycomb-studio
CGO_ENABLED=0 go build ./honeycomb/cmd/honeycombd
CGO_ENABLED=0 go build ./honeycomb/cmd/hc
./honeycomb-studio
```

詳細なリファレンスはこちら：

- [CLI・パッケージングリファレンス](./docs/cli.md) — 全 8 バイナリのフラグ、ユーザーサービス（`honeycombd service`）、macOS DMG・iOS TestFlight / Web パッケージング
- [オーケストレーションガイド](./docs/orchestration.md) — 競合しないバッチ委譲、クォータ、ワーキングコピー、PR マージトレイン
- [リソースアーキテクチャ](./docs/resource-architecture.md) — 共有 MCP プール、ツールチェーンキャッシュ、ストレージ管理、設定ホットリロード
- [Mobile Companion ガイド](./apps/mobile/cmd/honeycomb-companion/README.md) — モバイルビルド、ペアリング、iOS TestFlight 設定
- [WorkBee 単体ガイド](./workbee/README.md) — `workbee` の単体ビルドと実行方法
- [コントリビュート・設計規約](./CONTRIBUTING.md) — モジュール依存ルール、検証スクリプト、開発フロー
- [変更履歴](./CHANGELOG.md) | [セキュリティポリシー](./SECURITY.md) | [ライセンス（MIT）](./LICENSE)

## サードパーティフォント

HoneyComb Studio は **Inter** および **Fira Code** の Latin サブセット可変 TTF フォントを同梱しています（CJK および絵文字は OS フォントへフォールバック）。いずれも SIL Open Font License 1.1 の下で提供されます：[Inter](./THIRD_PARTY_LICENSES/Inter-OFL.txt)、[Fira Code](./THIRD_PARTY_LICENSES/FiraCode-OFL.txt)。
