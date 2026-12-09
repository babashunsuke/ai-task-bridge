#!/bin/sh
# postrm: パッケージ削除後
#
# 注意: `set -e` は有効のままにしつつ、個々の削除が失敗しても
# パッケージ操作全体を失敗させないよう `|| true` を付けています
# (存在しないファイルや権限不足で apt purge が失敗するのを防ぐ)。
set -e

case "$1" in
  purge)
    # purge 時のみユーザーデータを削除する
    rm -rf /var/lib/ai-task-bridge || true
    rm -rf /var/backups/ai-task-bridge || true
    rm -rf /srv/ai-task-exchange || true
    rm -f /etc/credstore.encrypted/gitea_token || true
    if getent passwd ai-task-bridge >/dev/null 2>&1; then
      deluser --system ai-task-bridge >/dev/null 2>&1 || true
    fi
    ;;
  remove)
    # remove 時はデータを残す(設定ファイルは dpkg が conffile として処理)
    :
    ;;
esac

exit 0
