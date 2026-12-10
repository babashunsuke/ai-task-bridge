# インストール手順書

対象: Ubuntu 24.04 LTS / 26.04 LTS (amd64)、配置先の例: `sample-host-01` (省電力 x86_64 マシン)

## 0. 前提確認

```bash
uname -m                      # x86_64 であること
cat /etc/os-release | head -2 # Ubuntu 24.04 / 26.04
```

### Go のバージョンについて(重要)

* 本プロジェクトの `go.mod` は `go 1.26.0` を要求します
  (依存の `modernc.org/sqlite` と `golang.org/x/sys` が Go 1.26 以上を要求するため)。
* Go 1.25 以前の環境では、ビルド時に Go ツールチェーンが自動ダウンロードされます
  (Go 1.21+ の toolchain 機能。要インターネット接続)。
* オフラインビルドが必要な場合は、事前に Go 1.26 以降をインストールしてください。

確認:
```bash
go version   # go1.25.14 でも go1.26.0 以上でも可(自動取得)
```

## 1. ビルド

```bash
git clone https://github.com/babashunsuke/ai-task-bridge.git
cd ai-task-bridge
make build cli        # CGO 無効・静的リンクでビルド
ls -l bin/            # ai-task-bridge, ai-task-bridge-cli
```

`make check` で vet + テスト(-race)も実行できます。

## 2. インストール

### 2-A. DEB パッケージからインストール(推奨)

`make deb` で生成した `.deb` を `apt` で導入する方法です。ユーザー作成・ディレクトリ作成・
DB 初期化・サービス有効化は `postinst` が自動で行います。

```bash
# ビルド環境側
make deb                       # dist/ai-task-bridge_0.1.0_amd64.deb を生成
make deb-verify                # 内容確認(任意)

# 配置先ホストへ転送してインストール
sudo apt install ./ai-task-bridge_0.1.0_amd64.deb
#   ※ apt を使うと依存(adduser)も解決されます。dpkg -i でも可(依存が既にあれば)
```

インストールされる内容:

| パス | 内容 | 種別 |
|---|---|---|
| `/usr/bin/ai-task-bridge`, `/usr/bin/ai-task-bridge-cli` | 実行ファイル(静的リンク) | |
| `/etc/ai-task-bridge/config.yaml` | 設定ファイル | **初回のみ生成**(アップグレードで上書きされない) |
| `/lib/systemd/system/ai-task-bridge.service` | systemd ユニット | |
| `/usr/share/doc/ai-task-bridge/` | README・設計/運用ドキュメント・Caddy 例・ライセンス | |
| `/var/lib/ai-task-bridge`, `/srv/ai-task-exchange`, `/var/backups/ai-task-bridge` | ランタイム dir(所有者 `ai-task-bridge`) | |
| `/etc/credstore.encrypted` | 暗号化 Credentials 用 dir(0700) | |

インストール後の操作:

```bash
sudo vi /etc/ai-task-bridge/config.yaml
sudo systemctl start ai-task-bridge
sudo systemctl status ai-task-bridge
```

アンインストール:

```bash
sudo apt remove ai-task-bridge    # データ・設定は保持
sudo apt purge ai-task-bridge     # データ・ユーザー・設定も削除
```

> 注意: `prerm` はサービスを停止・無効化し、`postrm` の `purge` 時のみ
> `/var/lib/ai-task-bridge`, `/srv/ai-task-exchange`, `/var/backups/ai-task-bridge`,
> `/etc/credstore.encrypted/gitea_token` と専用ユーザーを削除します。
> 成果物 `/srv/ai-task-exchange` は作業結果を含むため、purge 前に必ずバックアップしてください。

#### 設定ファイルの扱い(重要)

`/etc/ai-task-bridge/config.yaml` は dpkg の conffile ではなく、`postinst` が
**存在しないときだけ**テンプレートから生成します。したがって:

- **アップグレードで設定が勝手に書き換わることはありません**
- 新バージョンの既定値は `/usr/share/doc/ai-task-bridge/examples/config.yaml.example` に置かれます
- 既存設定とテンプレートに差がある場合、`postinst` がインストール時に次のように通知します

```
ai-task-bridge: 設定ファイルは既存のものを保持しています(上書きしていません): /etc/ai-task-bridge/config.yaml
ai-task-bridge: このバージョンの既定値を含むテンプレート: /usr/share/doc/ai-task-bridge/examples/config.yaml.example
ai-task-bridge: 差分の確認例: diff -u ... 
```

既定値の変更を取り込みたい場合は手動で反映してください。

> **設定の構文チェックについて**
> 設定は未知のフィールドをエラーにします(`KnownFields`)。バージョンアップで
> 項目が削除された場合、古い設定は `config validate` でエラーになります。
> その場合はエラー箇所を削除するか、最新のテンプレートを基に見直してください。

```bash
diff -u /etc/ai-task-bridge/config.yaml \
        /usr/share/doc/ai-task-bridge/examples/config.yaml.example
sudo cp /usr/share/doc/ai-task-bridge/examples/config.yaml.example \
        /etc/ai-task-bridge/config.yaml.new   # 確認してから置き換える
```

`apt purge` 時のみ設定も削除されます(`apt remove` では残ります)。

### 2-B. インストールスクリプトからインストール

```bash
sudo ./scripts/install.sh ./bin/ai-task-bridge ./bin/ai-task-bridge-cli ./configs/config.yaml.example
```

スクリプトが行うこと:
1. 専用システムユーザー `ai-task-bridge` 作成(ログイン不可)
2. `/var/lib/ai-task-bridge`, `/srv/ai-task-exchange`, `/var/backups/ai-task-bridge`,
   `/etc/ai-task-bridge`, `/etc/credstore.encrypted` 作成
3. 実行ファイルを `/usr/bin/` へ配置(doc は `/usr/share/doc/ai-task-bridge/`)
4. 設定サンプルを `/etc/ai-task-bridge/config.yaml` へ配置(既存は保持)
5. systemd ユニット配置 + `daemon-reload`
6. DB マイグレーション実行
7. サービス有効化

## 3. 設定

最短で動かす場合は `configs/config.minimal.yaml` を雛形にしてください(必須項目のみ)。
全項目を確認したい場合は `configs/config.yaml.example` を参照してください
(各セクションに `[必須]` / `[任意]` を明記しています)。

`/etc/ai-task-bridge/config.yaml` を編集します。最低限:

- `server.listen`: リバースプロキシ背後なら `127.0.0.1:8140`
- `database.path`: 既定 `/var/lib/ai-task-bridge/bridge.db`
- `storage.root`: 既定 `/srv/ai-task-exchange`
- `gitea.url` / `gitea.enabled`
- `projects[]`: プロジェクトキーと Gitea リポジトリの対応

検証:
```bash
sudo -u ai-task-bridge ai-task-bridge-cli --config /etc/ai-task-bridge/config.yaml config validate
```

## 4. Gitea トークンの登録

Gitea でトークンを発行したら(Settings → Applications → Generate New Token、
スコープは **`write:issue`** のみ)、1コマンドで登録できます。

```bash
sudo ai-task-bridge-cli --config /etc/ai-task-bridge/config.yaml gitea-token set
#   → トークンの入力が求められます(入力は画面に表示されません)
```

これだけで暗号化(TPM2)と配置が完了します。続けて確認してください。

```bash
sudo ai-task-bridge-cli --config /etc/ai-task-bridge/config.yaml gitea-token check
#   OK: decrypted /etc/credstore.encrypted/gitea_token (length 40)
#   OK: authenticated to http://gitea.example.internal:3000
```

設定で Gitea を有効にします(`token_credential` の名前は既定で `gitea_token`)。

```yaml
gitea:
  enabled: true
  url: "http://gitea.example.internal:3000"
  token_credential: "gitea_token"
```

```bash
sudo systemctl restart ai-task-bridge
sudo systemctl status ai-task-bridge
```

### オプションと管理

| コマンド | 内容 |
|---|---|
| `gitea-token set` | トークンを暗号化して登録(入力は非表示) |
| `gitea-token set --no-tpm2` | TPM2 が使えない環境向け(host 鍵で暗号化) |
| `gitea-token set --file PATH` | ファイルからトークンを読む(非対話・自動化向け) |
| `gitea-token set --credential NAME` | Credential 名を変更する(既定 `gitea_token`) |
| `gitea-token check` | 復号できるか、Gitea に認証できるかを確認 |
| `gitea-token remove` | 登録したトークンを削除 |

> `CREDENTIALS_DIRECTORY` は systemd が自動で設定するため、手動設定は不要です。
> `--with-key=host+tpm2` で暗号化したファイルはそのマシンでのみ復号できます。

## 5. エージェント(クライアント)の登録

```bash
CONF=/etc/ai-task-bridge/config.yaml

# requester (ADOã¨ã¼ã¸ã§ã³ã)
sudo ai-task-bridge-cli --config $CONF agent add \
  --id ado-agent --name "AdoAgent" --role requester --projects sample-product

# worker (Linux AI)
sudo ai-task-bridge-cli --config $CONF agent add \
  --id sample-worker-agent --name "SampleWorker" --role worker \
  --projects sample-product --types bug-reproduction,code-analysis,test-plan

# observer (閲覧のみ)
sudo ai-task-bridge-cli --config $CONF agent add \
  --id viewer --name "Viewer" --role observer
```

表示されるトークンをクライアント設定(`docs/mcp-clients/`)に設定します。
**表示はこの一度きりです。**

## 6. 起動と確認

```bash
sudo systemctl start ai-task-bridge
sudo systemctl status ai-task-bridge
curl -s http://127.0.0.1:8140/healthz     # {"status":"ok",...}
sudo journalctl -u ai-task-bridge -n 50
```

Gitea 接続確認:
```bash
sudo ai-task-bridge-cli --config /etc/ai-task-bridge/config.yaml gitea ping
```

## 7. TLS / リバースプロキシ(Caddy)

```bash
sudo cp deploy/caddy/Caddyfile.example /etc/caddy/sites/ai-task-bridge.caddy
# ドメイン・証明書・許可 IP 帯を環境に合わせて編集
sudo caddy validate --config /etc/caddy/Caddyfile
sudo systemctl reload caddy
```

既存の Caddy 設定に追記する場合も、専用サイトブロックとして追加してください
(既存サービスへの影響を避けるため)。

## 8. 動作確認シナリオ(簡易)

```bash
CONF=/etc/ai-task-bridge/config.yaml
# 依頼登録 → 一覧 → 詳細
sudo ai-task-bridge-cli --config $CONF task create \
  --project sample-product --type bug-reproduction \
  --title "接続確認テスト" --description "インストール確認" --priority low
sudo ai-task-bridge-cli --config $CONF task list
sudo ai-task-bridge-cli --config $CONF task show TASK-000001
```

MCP 経由の確認は `docs/mcp-clients/README.md` の curl 例を参照してください。

## 9. アンインストール

```bash
sudo ./scripts/uninstall.sh          # サービス・バイナリ・設定を削除(データは保持)
sudo ./scripts/uninstall.sh --purge  # データ・ユーザーも削除
```

## 10. トラブルシューティング

| 症状 | 確認点 |
|---|---|
| 起動しない | `sudo systemctl status ai-task-bridge` の `hint:` を読む(原因と対処が出ます)。詳細は `journalctl -u ai-task-bridge -n 100` |
| `Credential "gitea_token" が見つかりません` | `/etc/credstore.encrypted/gitea_token` と `ImportCredential` 名(または `LoadCredentialEncrypted` 名) |
| `Embedded credential name 'gitea_token' does not match filename '-gitea_token', refusing` / `status=243/CREDENTIALS` | ユニットの `LoadCredentialEncrypted=-gitea_token:...` を `ImportCredential=gitea_token` に直す(先頭の `-` は名前の一部と解釈される) |
| `Failed to open specified TCTI device file /dev/tpmrm0: Operation not permitted` / `Failed to set up credentials: Protocol error` / `status=243/CREDENTIALS` | TPM2 復号に `/dev/tpmrm0` が必要。ユニットで `PrivateDevices=false` と `SupplementaryGroups=tss` を設定する。または `gitea-token set --no-tpm2` で host 鍵のみの暗号化に切り替える |
| 401 | クライアントのトークン。`agent list` で有効か |
| 403 | ロール/プロジェクト権限 |
| Gitea 同期失敗 | `gitea status` → `gitea ping` → `gitea resync` |
| ストレージ容量超過 | `status` の `storage_used_bytes`/`storage_free_bytes` |

## 11. 起動しないときの読み方

設定不足や環境の問題でサービスが起動しない場合、**原因と対処が `hint:` として表示されます**。

```bash
sudo systemctl status ai-task-bridge
#   ...
#   error: cannot obtain the Gitea token: Credential "gitea_token" was not found...
#
#   hint:
#     The Gitea token is not registered.
#       Either store it (encrypted, recommended):
#         sudo ai-task-bridge-cli --config /etc/ai-task-bridge/config.yaml gitea-token set
#       or disable Gitea for now:
#         set gitea.enabled: false in /etc/ai-task-bridge/config.yaml
```

`systemctl status` で切れている場合はジャーナルで確認します。

```bash
sudo journalctl -u ai-task-bridge -n 30 --no-pager
```

### 表示される hint の一覧

| 症状 | 表示されるヒントの要点 |
|---|---|
| Gitea トークン未登録 | `gitea-token set` で登録する、または `gitea.enabled: false` にする |
| 設定ファイルが無い | サンプルをコピーして編集する |
| 設定が不正(未知キー等) | `config validate` と `diff` で現行版と比較する |
| ポートが使用中 | `ss -tlnp` で確認し `server.listen` を変更する |
| 権限エラー | `/var/lib/ai-task-bridge` と `/srv/ai-task-exchange` の所有者を確認 |
| DB を開けない | `db migrate` を実行する |

どのパターンにも当てはまらない場合は、`sudo journalctl -u ai-task-bridge -n 50` を確認するよう案内が出ます。
