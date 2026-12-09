# 運用手順書

日常運用の手順をまとめます。管理者向け詳細は `docs/agents/administrator.md` も参照。

## 1. サービス管理

```bash
sudo systemctl start ai-task-bridge
sudo systemctl stop ai-task-bridge
sudo systemctl restart ai-task-bridge
sudo systemctl status ai-task-bridge
sudo journalctl -u ai-task-bridge -f
```

## 2. 状態確認

```bash
CONF=/etc/ai-task-bridge/config.yaml
sudo ai-task-bridge-cli --config $CONF status
#   tasks_total / tasks_queued / tasks_active
#   gitea_enabled / gitea_pending / gitea_failed
#   storage_used_bytes / storage_free_bytes
curl -s http://127.0.0.1:8140/healthz
```

## 3. タスク監視

```bash
# 未処理・作業中
sudo ai-task-bridge-cli --config $CONF task list --status queued
sudo ai-task-bridge-cli --config $CONF task list --status running

# 追加情報待ち(依頼元の対応待ち)
sudo ai-task-bridge-cli --config $CONF task list --status waiting-information

# 停止・失敗
sudo ai-task-bridge-cli --config $CONF task list --status blocked
sudo ai-task-bridge-cli --config $CONF task list --status failed

# 詳細
sudo ai-task-bridge-cli --config $CONF task show TASK-000012
```

停止・失敗タスクの対応:
```bash
sudo ai-task-bridge-cli --config $CONF task retry TASK-000012 --reason "ワーカー復旧後に再実行"
sudo ai-task-bridge-cli --config $CONF task cancel TASK-000012 --reason "不要になった"
```

## 4. Gitea 同期の運用

```bash
sudo ai-task-bridge-cli --config $CONF gitea status   # pending/failed 件数と直近エラー
sudo ai-task-bridge-cli --config $CONF gitea resync   # 失敗分を再試行対象に
```

* 同期は自動(既定30秒間隔)。`gitea_pending` が増え続ける場合はトークン/URL を確認。
* Issue は `TASK-ID` マーカーで重複作成を防止しています。
* Gitea Issue 上のラベル変更・クローズはタスク状態に反映されません(正本は SQLite)。

## 4.1 Gitea トークンの管理

```bash
sudo ai-task-bridge-cli --config $CONF gitea-token check    # 復号・認証の確認
sudo ai-task-bridge-cli --config $CONF gitea-token set      # 再登録/ローテーション
sudo ai-task-bridge-cli --config $CONF gitea-token remove   # 削除
```

ローテーション手順:
1. Gitea で新しいトークンを発行
2. `gitea-token set` で上書き登録
3. `sudo systemctl restart ai-task-bridge`
4. `gitea-token check` と `gitea ping` で確認
5. Gitea 側で古いトークンを失効

## 5. バックアップ

```bash
# DB スナップショット
sudo ai-task-bridge-cli --config $CONF backup

# 成果物
sudo rsync -a --delete /srv/ai-task-exchange/ /backup/ai-task-exchange/
```

日次 cron の例(`/etc/cron.d/ai-task-bridge`):
```
15 3 * * * root /usr/bin/ai-task-bridge-cli --config /etc/ai-task-bridge/config.yaml backup >/dev/null 2>&1
30 3 * * * root rsync -a --delete /srv/ai-task-exchange/ /backup/ai-task-exchange/
```

### 成果物の掃除(保持期間)

`/srv/ai-task-exchange` は放置すると増え続けます。`cleanup` で整理します。

```bash
# 1. まず対象を確認(削除はしない)
sudo ai-task-bridge-cli --config $CONF cleanup

# 2. 実行
sudo ai-task-bridge-cli --config $CONF cleanup --apply

# 日数・監査ログ保持を一時的に変える
sudo ai-task-bridge-cli --config $CONF cleanup --days 180 --audit-days 365 --apply
```

**削除されるもの**:完了かつ元システムへ反映済みの古いタスクの、成果物の実ファイルと
メタデータ(`category: input` は除外)。

**残るもの**:タスク・結果・コメント・監査ログ(監査ログのみ `audit_days` で別管理)。

**絶対に削除されないもの**:
- 進行中・待機中・停止中のタスク
- 完了でも**未レビュー(pending)/ 修正依頼中(revision-requested)** の結果を持つタスク
- 完了でも**元システムへ未反映**(`acknowledge_result` 未実施)のタスク

自動実行を有効にする場合は設定で:

```yaml
retention:
  enabled: true
  run_at: "03:00"
  completed_task_days: 365
  audit_days: 365
```

`enabled: false`(既定)なら自動削除は行われません。誤削除が怖い場合は手動運用を推奨します。

## 6. リストア

```bash
sudo systemctl stop ai-task-bridge
sudo cp /var/backups/ai-task-bridge/ai-task-bridge-YYYYMMDDHHMMSS.db \
        /var/lib/ai-task-bridge/bridge.db
sudo chown ai-task-bridge:ai-task-bridge /var/lib/ai-task-bridge/bridge.db
sudo rm -f /var/lib/ai-task-bridge/bridge.db-wal /var/lib/ai-task-bridge/bridge.db-shm
sudo systemctl start ai-task-bridge
curl -s http://127.0.0.1:8140/healthz
```

## 7. エージェント・トークン管理

```bash
sudo ai-task-bridge-cli --config $CONF agent list
sudo ai-task-bridge-cli --config $CONF agent add --id sample-agent --name SampleAgent \
  --role worker --projects sample-product,development-tools --types code-analysis,documentation
sudo ai-task-bridge-cli --config $CONF agent disable sample-agent   # 漏洩時は即時無効化
```

ローテーション手順:
1. 新しいトークンで同じ `--id` を `agent add`(上書き)
2. クライアント設定を更新
3. クライアントを再起動

## 8. プロジェクト追加

`config.yaml` の `projects` に追記 → `config validate` → `systemctl restart`。

## 9. 定期メンテナンス(推奨: 月次)

- [ ] `gitea_failed` が 0 か
- [ ] `storage_free_bytes` に余裕があるか
- [ ] `blocked` / `failed` の放置タスクが無いか
- [ ] 監査ログに不審な操作が無いか
  ```bash
  sqlite3 /var/lib/ai-task-bridge/bridge.db \
    "SELECT at,actor,action,task_id,result FROM audit_logs WHERE result<>'ok' ORDER BY id DESC LIMIT 50;"
  ```
- [ ] バックアップが取得・検証できているか(リストア試行)
- [ ] トークンの棚卸し(`agent list` と実クライアントの突合)
- [ ] 期限切れリースの回収が機能しているか(`journalctl | grep '回収'`)

## 10. 障害時の一次切り分け

| 状況 | 確認 | 対応 |
|---|---|---|
| サービス停止 | `systemctl status`, `journalctl` | 設定/DB/権限を確認して再起動 |
| MCP が 401 | クライアントのトークン、`agent list` | トークン再発行 |
| タスクが進まない | `task list --status queued` | worker の稼働、トークン権限、`cancel/retry` |
| タスクが blocked のまま | `task show` の `block_reason` | 依頼元に情報提供を依頼、`release/retry` |
| Gitea に Issue が出ない | `gitea status`, `gitea ping` | URL/トークン確認、`gitea resync` |
| DB 破損の疑い | `sqlite3 ... "PRAGMA integrity_check;"` | バックアップからリストア |
