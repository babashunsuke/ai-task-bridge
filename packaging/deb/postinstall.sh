#!/bin/sh
# postinst: パッケージインストール後
set -e

case "$1" in
  configure)
    # 専用システムユーザーの作成(既存ならスキップ)
    if ! getent passwd ai-task-bridge >/dev/null 2>&1; then
      if ! adduser --system --group --no-create-home \
        --home /var/lib/ai-task-bridge \
        --shell /usr/sbin/nologin \
        --quiet ai-task-bridge; then
        echo "ai-task-bridge: システムユーザーの作成に失敗しました" >&2
        exit 1
      fi
    fi

    # ディレクトリの所有者・パーミッションを保証
    install -d -m 0750 -o ai-task-bridge -g ai-task-bridge /var/lib/ai-task-bridge
    install -d -m 0750 -o ai-task-bridge -g ai-task-bridge /srv/ai-task-exchange
    install -d -m 0750 -o ai-task-bridge -g ai-task-bridge /var/backups/ai-task-bridge
    install -d -m 0750 -o root -g ai-task-bridge /etc/ai-task-bridge
    install -d -m 0700 -o root -g root /etc/credstore.encrypted
    if [ -f /etc/ai-task-bridge/config.yaml ]; then
      chown root:ai-task-bridge /etc/ai-task-bridge/config.yaml || true
      chmod 0640 /etc/ai-task-bridge/config.yaml || true
    fi

    # データベースの初期化(既存 DB には触れない: マイグレーションのみ)
    if [ -x /usr/bin/ai-task-bridge-cli ] && [ -f /etc/ai-task-bridge/config.yaml ]; then
      if command -v setpriv >/dev/null 2>&1; then
        setpriv --reuid=ai-task-bridge --regid=ai-task-bridge --clear-groups \
          /usr/bin/ai-task-bridge-cli --config /etc/ai-task-bridge/config.yaml db migrate \
          >/dev/null 2>&1 || true
      else
        su -s /bin/sh -c \
          "/usr/bin/ai-task-bridge-cli --config /etc/ai-task-bridge/config.yaml db migrate" \
          ai-task-bridge >/dev/null 2>&1 || true
      fi
    fi

    # サービス有効化(自動起動)。起動は管理者が明示的に行う。
    if command -v systemctl >/dev/null 2>&1; then
      systemctl daemon-reload >/dev/null 2>&1 || true
      systemctl enable ai-task-bridge.service >/dev/null 2>&1 || true
    fi
    ;;
esac

exit 0
