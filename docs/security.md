# セキュリティ設計書

## 1. 脅威モデルと方針

| 脅威 | 対策 |
|---|---|
| ブリッジ経由での Azure DevOps 不正アクセス | ADO アクセス機能を実装しない。PAT を受け取らない |
| 認証情報の漏洩 | トークンは SHA-256 のみ保存、Credentials 経由で供給、ログ出力禁止 |
| 他 AI へのなりすまし | クライアント識別子はトークンからサーバ側で確定。引数の agent_id は無視/拒否 |
| 権限外操作 | ロール×ツール×プロジェクトの認可を各ツール入口で検証 |
| パス脱出・任意ファイル読み書き | 保存領域相対パスのホワイトリスト + シンボリックリンク検査。汎用 FS API なし |
| ストレージ枯渇 | ファイル単位/合計サイズ上限を設定で制御 |
| 依頼文に埋め込まれた命令(プロンプトインジェクション) | 依頼文はデータとして扱う。汎用シェル実行機能を持たない |
| 元システムへの無承認反映 | `acknowledge_result` は承認済み結果のみ。反映自体は ADOã¨ã¼ã¸ã§ã³ã の人間承認後 |
| サービス権限昇格 | systemd で非 root・多層サンドボックス |

## 2. 認証

* 方式: クライアントごとの Bearer トークン(`Authorization: Bearer` / `X-API-Key`)。
* 保存: `agents.token_sha256`(SHA-256 hex)。平文・可逆暗号は保存しない。
* 供給: systemd の `LoadCredentialEncrypted` で登録した Credential を
  `$CREDENTIALS_DIRECTORY/<名前>` から読む。`CREDENTIALS_DIRECTORY` は
  systemd が自動設定するため、**手動で環境変数を設定する必要はない**。
  開発環境(systemd を使わない場合)に限り、環境変数 `AI_TASK_BRIDGE_<名前(大文字)>` でも渡せる。
* 比較: DB 検索一致後、定数時間比較(`crypto/subtle`)で再確認。
* 失効: `agents.enabled=0` で即時拒否。ローテーションは `agent add` で上書き。
* 将来拡張: `AuthMiddleware` が Principal をコンテキストに載せる構造のため、
  OAuth/OIDC へ差し替え可能(`internal/auth` のみ変更)。

## 3. 認可

* ロール: requester / worker / observer / admin。
* 権限表: `internal/auth/policy.go` の `rolePermissions`。ツール入口で必ず `auth.Check`。
* プロジェクト: `agents.supported_projects_json`。空は全許可(admin 含む)。
* 作業種別: `agents.supported_task_types_json`。
* 依頼元限定操作: requester は自分が登録したタスクのみ cancel/retry 可能。

## 4. 通信

* 前提: HTTPS(リバースプロキシで TLS 終端)。`deploy/caddy/Caddyfile.example` で LAN/VPN に限定。
* ブリッジは `127.0.0.1:8140` で待ち受け、外部公開しない構成を推奨。
* インターネットへの自発的送信は行わない(Gitea 以外の外向き通信はなし)。
* DNS リバインディング対策は SDK の localhost 保護が有効。

## 5. データ保護

* SQLite 正本、Gitea はビュー。Gitea 側の変更はタスク状態に影響しない。
* 成果物は `/srv/ai-task-exchange` 配下にプロジェクト/タスク/run 単位で分離。
* パス検証(`internal/storage/store.go`):
  - 絶対パス拒否、`..` 拒否、`filepath.Rel` による root 配下確認
  - 中間ディレクトリの `EvalSymlinks` で脱出検査、末端のシンボリックリンク拒否
  - ファイル名は allow-list 正規表現
* サイズ制限: `max_file_bytes` / `max_upload_bytes` / `max_total_bytes`。

## 6. ログ・監査

* `log/slog` 構造化ログ。トークン・Credentials は出力しない
  (認証失敗時も理由コードのみ。`internal/mcpserver.AuthMiddleware`)。
* 監査ログ `audit_logs`: submit/claim/start/comment/result/review/acknowledge/complete 等。
  秘匿情報は含めない。
* エラーレスポンスはコード/メッセージ/retryable のみ。Gitea のトークンはエラー本文にも出さない。

## 7. systemd ハードニング

`deploy/systemd/ai-task-bridge.service`:
- `User=ai-task-bridge`(非 root)
- `NoNewPrivileges`, `ProtectSystem=strict`, `ProtectHome`, `PrivateTmp`
- `PrivateDevices=false` + `SupplementaryGroups=tss`
  → **TPM2 暗号化資格情報を使う場合の必須条件**。systemd は exec 前に
  `/dev/tpmrm0` で資格情報を復号するため、`PrivateDevices=true` だと
  `Failed to open specified TCTI device file /dev/tpmrm0: Operation not permitted`
  → `Failed to set up credentials: Protocol error`
  (`status=243/CREDENTIALS`) で起動に失敗する。`/dev/tpmrm0` は
  `crw-rw---- tss:tss` なのでサービスユーザを `tss` グループに入れる。
  `PrivateDevices=true` を維持したい場合は `gitea-token set --no-tpm2`
  (host 鍵のみ)で登録する。
- `ProtectKernel*`, `ProtectControlGroups`, `ProtectClock`, `ProtectHostname`, `ProtectProc=invisible`
- `RestrictNamespaces`, `RestrictRealtime`, `RestrictSUIDSGID`, `LockPersonality`
- `MemoryDenyWriteExecute`, `RestrictAddressFamilies=AF_INET AF_INET6 AF_UNIX`
- `SystemCallFilter=@system-service`、`CapabilityBoundingSet=`(全ケイパビリティ剥奪)
- `ReadWritePaths` で書き込み先を限定
- `ImportCredential=gitea_token`
  → systemd が `/etc/credstore.encrypted/` 等から資格情報を探して復号し、
  `/run/credentials/<unit>/gitea_token` に置いて `CREDENTIALS_DIRECTORY` を自動設定する。
  見つからなければ何も渡さない(「省略可能」を glob で実現)。要 systemd 254 以降。

> **`LoadCredentialEncrypted=-NAME:PATH` と書いてはいけない。**
> systemd は先頭の `-` を「省略可能」ではなく**資格情報名の一部**として解釈するため、
> ファイルに埋め込まれた名前 `NAME` と要求された名前 `-NAME` が一致せず、
> `Embedded credential name '…' does not match filename '-…', refusing` で
> ユニットが `status=243/CREDENTIALS` で起動に失敗する。
> `LoadCredential=`/`LoadCredentialEncrypted=` は平文ファイルが無くても致命的ではないので、
> `-` を付ける必要自体がない。
> `gitea-token check` はこの誤記を検出して警告する。

TPM2 を使う場合:
```
systemd-creds encrypt --with-key=host+tpm2 --name=gitea_token <token> /etc/credstore.encrypted/gitea_token
```
TPM2 が無い環境では `--with-key=host`(host 秘密鍵で暗号化)。

## 8. 実行環境側で必要な強制(重要)

設計書 §14 のとおり、**constraints フラグだけでは安全性は保証されない**。
Linux AI の実行ホスト側で以下を強制すること:

- ソース変更禁止: 対象リポジトリを read-only でマウント / 専用ワークツリー + 書き込みは patch 出力のみ
- 本番アクセス禁止: ネットワークポリシー(firewall / egress 制御)で本番セグメントを遮断
- ネットワークテスト制限: `constraints.allowed_hosts` を firewall に反映
- 破壊的コマンド禁止: サンドボックス(コンテナ/namespace)で分離

## 9. 未実装・今後の改善

- OAuth/OIDC 認証(拡張点は用意済み)
- 成果物の認証付き HTTP アップロード/ダウンロード(現状は共通ストレージ + SHA-256 検証)
- retention による自動削除(現状は手動)
- レート制限(現状は `max_concurrent_per_agent` と本文サイズ上限のみ)
