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
    # 設定は postinst が生成するため dpkg 管理外。purge 時のみ削除する。
    rm -rf /etc/ai-task-bridge || true
    if getent passwd ai-task-bridge >/dev/null 2>&1; then
      deluser --system ai-task-bridge >/dev/null 2>&1 || true
    fi
    ;;
  remove)
    # remove 時はデータも設定も残す(再インストール時に引き継げるように)
    :
    ;;
esac

exit 0
