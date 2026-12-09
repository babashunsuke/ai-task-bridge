#!/bin/sh
# prerm: パッケージ削除前
set -e

case "$1" in
  remove|deconfigure)
    if command -v systemctl >/dev/null 2>&1; then
      systemctl disable --now ai-task-bridge.service >/dev/null 2>&1 || true
    fi
    ;;
  upgrade|failed-upgrade)
    # アップグレード時はサービスを停止しない(nfpm が daemon-reload する)
    ;;
esac

exit 0
