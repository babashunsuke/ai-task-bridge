# AI Task Bridge

**[English README](README.md)**

異なる環境で動作する複数の AI エージェント間で、作業依頼・情報交換・進捗報告・成果物の受け渡しを行う
**MCP サーバ**(Go 実装)です。

Azure DevOps(ADOエージェント経由)と Linux 側 AI の間をつなぐ非同期の作業連携基盤であり、
Azure DevOps へアクセスする**プロキシではありません**。

```
Azure DevOps ⇔ ADOエージェント ⇔ AI Task Bridge ⇔ Linux AI
                       │
                       ├─ SQLite (正本: 状態・リース・結果・監査)
                       ├─ Gitea  (人間向け可視化: Issue)
                       └─ 共通ストレージ (/srv/ai-task-exchange: 成果物)
```

## 主な特徴

- **MCP Streamable HTTP** サーバ。公式 Go SDK (`github.com/modelcontextprotocol/go-sdk`) を使用
- **SQLite を正本**としたタスク管理。状態遷移・リース・実行回数・結果を一元管理
- **排他制御**: `BEGIN IMMEDIATE` + CAS で同一タスクの二重確保を構造的に防止
- **リース + heartbeat**: 異常終了した AI のタスクは期限後に自動回収。古いリースからの上書きを拒否
- **Gitea 同期**: アウトボックス + 指数バックオフで再試行。同期失敗でもタスク情報は消失しない
- **30 個の MCP ツール**: 依頼・作業管理・情報交換・成果物・結果レビュー
- **ロール認可**: requester / worker / observer / admin × プロジェクト × ツール
- **管理 CLI**: MCP を使わずに設定検証・DB 操作・Gitea 同期・バックアップ
- **systemd + Caddy** によるサービス運用例、暗号化 Credentials(TPM2 対応)

## インストール

```bash
# Debian パッケージを生成
make deb                    # dist/ai-task-bridge_<version>_amd64.deb
sudo apt install ./dist/ai-task-bridge_0.1.0_amd64.deb
sudo systemctl start ai-task-bridge
```

詳細は `docs/install.md`。

### 設定ファイル

ほとんどの項目は任意(既定値あり)です。実際に書く必要があるのは
`server.listen` / `database.path` / `storage.root` と `projects`(1件以上)だけです。

- `configs/config.minimal.yaml` — 最小構成(これだけで動作)
- `configs/config.yaml.example` — 全項目リファレンス(`[必須]` / `[任意]` を明記)

## クイックスタート(開発時)

```bash
# ビルド(静的リンク、CGO 不要)
make build cli

# ローカル確認
cat > /tmp/atb.yaml <<'EOF'
server: { listen: "127.0.0.1:8140", mcp_path: "/mcp" }
database: { path: "/tmp/atb/bridge.db" }
storage: { root: "/tmp/atb/exchange" }
gitea: { enabled: false }
projects:
  - key: sample-product
    name: "Sample Product"
    repositories:
      - { owner: example-org, repo: sample-product, primary: true }
log: { level: info, format: text }
EOF

./bin/ai-task-bridge-cli --config /tmp/atb.yaml db migrate
./bin/ai-task-bridge-cli --config /tmp/atb.yaml agent add \
  --id ado-agent --role requester --projects sample-product \
  --types bug-reproduction,test-plan,code-analysis
./bin/ai-task-bridge-cli --config /tmp/atb.yaml agent add \
  --id sample-worker-agent --role worker --projects sample-product \
  --types bug-reproduction,test-plan,code-analysis
./bin/ai-task-bridge --config /tmp/atb.yaml &
curl -s http://127.0.0.1:8140/healthz
```

`--types` はエージェントが依頼・作業できる task type を制限します。非 admin エージェントで
省略すると**全 task type が許可**されるため、対象を絞る場合は明示してください。

受け付ける `task_type` は次の値のみです(それ以外は `TASK_TYPE_NOT_ALLOWED` で拒否):

```text
bug-reproduction  test-plan  regression-test  integration-test  unit-test
code-analysis  code-review  root-cause-analysis  security-test  performance-test
documentation  technical-research  custom
```

### ツール呼び出しの注意点

引数名・型は推測しづらく、サーバ側で厳密に検証されます(未知のプロパティは即エラー)。

- 依頼本文は `body` ではなく `description`。
- `claim_next_task` の `project` は**配列**: `{"project": ["sample-product"]}`
  (文字列だとスキーマエラー)。
- `submit_result` に `details` は無い。`summary` と任意の `markdown` / `repro_status` /
  `environment` などを使う。

本番インストールは `docs/install.md`、AI クライアント設定は `docs/mcp-clients/` を参照。

> コード・設定・CLI 出力・ログ・エラーメッセージはすべて英語です。
> 本 README と `docs/` 配下の設計・運用ドキュメントは日本語です。

## ドキュメント

| ドキュメント | 内容 |
|---|---|
| [docs/requirements.md](docs/requirements.md) | 要件定義書(一般化版) |
| [docs/architecture.md](docs/architecture.md) | アーキテクチャ設計 |
| [docs/database.md](docs/database.md) | データベース設計 |
| [docs/mcp-tools.md](docs/mcp-tools.md) | MCP ツール仕様(30 ツール) |
| [docs/security.md](docs/security.md) | セキュリティ設計 |
| [docs/install.md](docs/install.md) | インストール手順 |
| [docs/operations.md](docs/operations.md) | 運用手順 |
| [docs/agents/ado-agent.md](docs/agents/ado-agent.md) | ADOエージェント(依頼元)向け指示書 |
| [docs/agents/linux-worker.md](docs/agents/linux-worker.md) | Linux AI(ワーカー)向け指示書 |
| [docs/agents/administrator.md](docs/agents/administrator.md) | 管理者向け指示書 |
| [docs/mcp-clients/README.md](docs/mcp-clients/README.md) | Pi / Hermes / ADOエージェントの接続設定例 |
| [docs/licenses.md](docs/licenses.md) | OSS ライセンス一覧 |

## ソースコード構成

```
cmd/ai-task-bridge/         サーバ本体
cmd/ai-task-bridge-cli/     管理 CLI
internal/config/            設定(YAML)読み込み・検証
internal/model/             ドメイン型(状態遷移グラフを含む)
internal/database/          SQLite 接続・マイグレーション・バックアップ
internal/task/              業務ロジック(状態・リース・結果・成果物)
internal/mcpserver/         MCP ツール定義・認証ミドルウェア
internal/agent/             (エージェント情報は internal/auth に統合)
internal/auth/              認証・認可ポリシー
internal/storage/           共通ストレージ(パス検証・ハッシュ)
internal/artifact/          (成果物ロジックは internal/task に統合)
internal/gitea/             Gitea クライアント・同期アウトボックス
internal/audit/             (監査シンクは internal/app に実装)
internal/scheduler/         リース回収・Gitea 同期の定期実行
internal/app/               組み立て(サーバ/CLI 共通)
internal/bridgeerr/         構造化エラー
migrations/                 SQLite マイグレーション
nfpm.yaml                   DEB パッケージ定義
packaging/deb/              maintainer scripts (postinst/prerm/postrm)
configs/                    設定サンプル
deploy/systemd/, deploy/caddy/  サービス・プロキシ設定例
scripts/                    インストール / アンインストール
tests/results/              テスト結果ログ(make test-report)
docs/                       設計・運用・エージェント向け文書
```

> パッケージ名について: 設計書の参考構成には `internal/agent`, `internal/artifact`, `internal/audit`
> が挙がっていますが、責務の重複を避けて `auth`, `task`, `app` に統合しています
> (logic の所在は上の表のとおり明記)。

## 開発

```bash
make build         # サーバ
make cli           # CLI
make test          # go test ./...
make test-race     # go test -race ./...
make vet           # go vet ./...
make check         # build + vet + test-race
make test-report   # テスト結果を tests/results/ に保存
make deb           # DEB パッケージ生成(要 nfpm, dpkg-deb)
make deb-verify    # 生成した DEB の内容確認
```

### 技術要件

- Go **1.26.0 以上**(`go.mod` の要求。依存の `modernc.org/sqlite` / `golang.org/x/sys` が Go 1.26 以上を要求)
  - Go 1.25 以前でも toolchain 自動ダウンロードでビルド可能(要ネットワーク)
- amd64 のみ、CGO 不要(静的リンク)
- Ubuntu 24.04 / 26.04 LTS

## 実装状況

### 実装済み

- MCP Streamable HTTP サーバ(認証付き)、30 ツール
- タスク登録・検索(get/list/find)、冪等キーによる重複防止
- 状態機械(11 状態、サーバ側検証)、キャンセル・再実行
- 排他確保(claim/claim_next)、リース、heartbeat、進捗、block/fail/release
- 期限切れリースの自動回収、古いリースの更新拒否
- 実行回数(run)ごとの履歴保持(再実行で結果を失わない)
- 情報要求 / 回答(waiting-information → 再開)
- 結果提出(構造化 JSON + Markdown 自動生成)、レビュー、修正依頼、反映済み通知、完了
- 成果物アップロード(Base64)/ 登録 / 一覧 / 取得メタデータ、SHA-256 検証
- パストラバーサル・シンボリックリンク脱出・サイズ超過の拒否
- Gitea Issue 作成 / コメント / ラベル / クローズ(アウトボックス + 再試行 + 重複防止)
- 認証(Bearer / X-API-Key、SHA-256 保存)、ロール・プロジェクト・ツール権限
- 監査ログ、構造化ログ、秘匿情報の非出力
- 管理 CLI(config validate / db migrate / status / task / artifact / gitea / agent / backup)
- systemd ユニット(多層サンドボックス)、Caddy 設定例、install/uninstall スクリプト
- 単体・統合テスト(task / storage / auth / gitea(mock) / database / MCP E2E)

### 未実装・制約

- **実際の Gitea への結合テストは未実施**(環境にトークンが無いため)。
  Gitea 連携はモックサーバによる自動テストのみ。`gitea ping` で接続確認は可能。
- 大容量成果物の認証付き HTTP アップロード/ダウンロード(現状は共通ストレージ + `register_artifact` と SHA-256 検証)
- retention による自動削除(`retention.enabled`、既定は無効)。対象は「完了 + 元システム反映済み + 未レビュー結果なし」に限定し、`cleanup --dry-run` で事前確認できます
- OAuth / OIDC 認証(拡張点のみ。現状は Bearer トークン)
- Webhook 通知、定期実行、タスク依存関係、サブタスク(将来拡張)
- レート制限
- 性能試験(負荷テスト)は未実施

## テスト結果

```
$ go test -race ./...
ok  github.com/babashunsuke/ai-task-bridge/internal/auth
ok  github.com/babashunsuke/ai-task-bridge/internal/database
ok  github.com/babashunsuke/ai-task-bridge/internal/gitea
ok  github.com/babashunsuke/ai-task-bridge/internal/mcpserver
ok  github.com/babashunsuke/ai-task-bridge/internal/storage
ok  github.com/babashunsuke/ai-task-bridge/internal/task
$ go vet ./...      # 指摘なし
```

詳細ログは `make test-report` で `tests/results/` に出力されます。

## セキュリティ上の注意

- 設定ファイルに秘密情報を書かないこと(トークンは systemd Credentials)
- `constraints`(ソース変更禁止・本番アクセス禁止)は **ワーカー側実行環境でも強制**してください。
  ブリッジのフラグだけでは安全性は保証されません(`docs/security.md` §8)。
- 通信は HTTPS 前提。待ち受けは `127.0.0.1` に限定し、Caddy で TLS 終端。

## ライセンス

[MIT License](LICENSE)

本ソフトウェアは個人の技術検証・参考実装として公開しています。特定の組織の運用や
セキュリティ要件への適合を保証するものではありません。導入時は自組織のポリシーに
照らして評価してください。
