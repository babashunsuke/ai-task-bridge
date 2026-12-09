# 管理者向け運用指示書

## 1. 初期設定

```bash
# 1. ビルド
make build cli

# 2. インストール(root 実行)
sudo ./scripts/install.sh ./bin/ai-task-bridge ./bin/ai-task-bridge-cli ./configs/config.yaml.example

# 3. 設定の編集
sudo vi /etc/ai-task-bridge/config.yaml
sudo -u ai-task-bridge ai-task-bridge-cli --config /etc/ai-task-bridge/config.yaml config validate

# 4. Gitea トークンの暗号化 Credentials 登録(TPM2 が使える場合)
echo -n '<GITEA_TOKEN>' | sudo systemd-creds encrypt --name=gitea_token \
  --with-key=host+tpm2 /dev/stdin /etc/credstore.encrypted/gitea_token
# TPM2 が無い場合: --with-key=host
ls -l /etc/credstore.encrypted/gitea_token   # 0600 root:root

# 5. 起動
sudo systemctl start ai-task-bridge
sudo systemctl status ai-task-bridge
curl http://127.0.0.1:8080/healthz
```

## 2. 認証情報(トークン)の発行・更新

```bash
# 新規発行(トークンは一度だけ表示される)
sudo ai-task-bridge-cli --config /etc/ai-task-bridge/config.yaml \
  agent add --id sample-agent --name "SampleAgent" --role worker \
  --projects sample-product,development-tools --types code-analysis,documentation

# 一覧
sudo ai-task-bridge-cli --config /etc/ai-task-bridge/config.yaml agent list

# 無効化(漏洩時など)
sudo ai-task-bridge-cli --config /etc/ai-task-bridge/config.yaml agent disable sample-agent

# トークンのローテーション: 同じ --id で新しいトークンを発行(上書き)
sudo ai-task-bridge-cli --config /etc/ai-task-bridge/config.yaml \
  agent add --id sample-agent --name "SampleAgent" --role worker --token <NEW_TOKEN>
```

* トークンは DB に SHA-256 で保存され、平文は残りません。
* ロール: `requester`(依頼・確認) / `worker`(作業) / `observer`(閲覧) / `admin`(全権)。

## 3. プロジェクト追加

`/etc/ai-task-bridge/config.yaml` の `projects` に追記します。ソース修正は不要です。

```yaml
projects:
  - key: new-product
    name: "New Product"
    gitea_owner: example-org
    gitea_repo: new-product
    repository: "example-org/new-product"
```

```bash
sudo systemctl reload-or-restart ai-task-bridge
sudo ai-task-bridge-cli --config /etc/ai-task-bridge/config.yaml config validate
```

## 4. エージェント追加

`agent add` で登録(上記 2. 参照)。`--projects` / `--types` を空にすると全許可になります。
最小権限で運用してください。

## 5. Gitea 同期障害への対応

```bash
# 状況確認
sudo ai-task-bridge-cli --config /etc/ai-task-bridge/config.yaml gitea status
sudo ai-task-bridge-cli --config /etc/ai-task-bridge/config.yaml gitea ping

# 失敗分を pending に戻す(次回同期で再試行)
sudo ai-task-bridge-cli --config /etc/ai-task-bridge/config.yaml gitea resync
sudo ai-task-bridge-cli --config /etc/ai-task-bridge/config.yaml gitea resync --task TASK-000012
```

* `gitea_outbox` は指数バックオフで自動再試行します(`max_attempts` 到達で `failed`)。
* **タスク情報は SQLite が正本** なので、Gitea 障害中もタスク登録・作業は継続できます。
* Issue 作成の二重登録は `dedup_key` と本文マーカー(`TASK-ID: TASK-000012`)で防止しています。

## 6. タスクの復旧

```bash
# 一覧・詳細
sudo ai-task-bridge-cli ... task list --status blocked
sudo ai-task-bridge-cli ... task show TASK-000012

# 詰まったタスクを再実行待ちに戻す
sudo ai-task-bridge-cli ... task retry TASK-000012 --reason "worker が異常終了"

# 不要ならキャンセル / 手動完了
sudo ai-task-bridge-cli ... task cancel TASK-000012 --reason "重複依頼"
sudo ai-task-bridge-cli ... task complete TASK-000012 --reason "手動で完了"
```

* 期限切れリースは60秒間隔で自動回収され `queued` に戻ります(`lease.reap_interval_seconds`)。
* リース回収・強制解放後は古いリースからの更新が拒否されます。

## 7. データ管理

### バックアップ

```bash
# 一貫スナップショット(VACUUM INTO)
sudo ai-task-bridge-cli ... backup
sudo ai-task-bridge-cli ... backup --out /var/backups/ai-task-bridge/manual.db
```

成果物は共通ストレージにあるため、併せてバックアップします:

```bash
rsync -a --delete /srv/ai-task-exchange/ /backup/ai-task-exchange/
```

### リストア

```bash
sudo systemctl stop ai-task-bridge
sudo cp /var/backups/ai-task-bridge/ai-task-bridge-YYYYMMDDHHMMSS.db \
        /var/lib/ai-task-bridge/bridge.db
sudo chown ai-task-bridge:ai-task-bridge /var/lib/ai-task-bridge/bridge.db
sudo rm -f /var/lib/ai-task-bridge/bridge.db-wal /var/lib/ai-task-bridge/bridge.db-shm
sudo systemctl start ai-task-bridge
```

### 保存期間(retention)

`retention.task_days` / `audit_days` / `artifact_days` で方針を設定します。
自動削除処理は現時点では未実装です(手動で以下を実行):

```bash
# 監査ログの古いもの
sqlite3 /var/lib/ai-task-bridge/bridge.db \
  "DELETE FROM audit_logs WHERE at < date('now','-365 days');"
```

## 8. ログ確認

```bash
sudo journalctl -u ai-task-bridge -f
sudo journalctl -u ai-task-bridge --since "1 hour ago" | grep '"level":"ERROR"'
```

監査ログは DB の `audit_logs` テーブルにも保存されます:

```bash
sqlite3 /var/lib/ai-task-bridge/bridge.db \
  "SELECT at,actor,action,task_id,result FROM audit_logs ORDER BY id DESC LIMIT 20;"
```

## 9. TLS / リバースプロキシ

`deploy/caddy/Caddyfile.example` を参照。Caddy は既存設定に追記もしくは専用サイトとして追加し、
`127.0.0.1:8080` へリバースプロキシします。アクセス元は LAN/VPN に限定してください。

## 10. セキュリティ運用チェックリスト

- [ ] 設定ファイルに秘密情報が無い(Token は Credentials のみ)
- [ ] `/etc/credstore.encrypted/` のパーミッションが 0600 root:root
- [ ] サービスは `ai-task-bridge` ユーザーで動作(非 root)
- [ ] HTTP はリバースプロキシで TLS 終端
- [ ] トークンは最小権限・定期ローテーション
- [ ] `journalctl` に秘匿情報が出ていない
