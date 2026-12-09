#!/bin/sh
# prerm: runs before the package is removed
set -e

case "$1" in
  remove|deconfigure)
    if command -v systemctl >/dev/null 2>&1; then
      systemctl disable --now ai-task-bridge.service >/dev/null 2>&1 || true
    fi
    ;;
  upgrade|failed-upgrade)
    # Do not stop the service during an upgrade (nfpm runs daemon-reload).
    ;;
esac

exit 0
