#!/usr/bin/env bash
# AI Task Bridge uninstall script
# User data (database, artifacts, configuration) is kept by default.
set -euo pipefail

PURGE=0
ASSUME_YES=0
for arg in "$@"; do
  case "$arg" in
    --purge) PURGE=1 ;;
    -y|--yes) ASSUME_YES=1 ;;
    -h|--help)
      echo "usage: $0 [--purge] [-y]"
      echo "  --purge  also delete data (database, artifacts, backups)"
      echo "  -y       do not prompt for confirmation"
      exit 0
      ;;
    *) echo "unknown argument: $arg" >&2; exit 1 ;;
  esac
done

if [[ $EUID -ne 0 ]]; then
  echo "run this as root (sudo $0)" >&2
  exit 1
fi

confirm() {
  if [[ $ASSUME_YES -eq 1 ]]; then return 0; fi
  read -r -p "$1 [y/N] " ans
  [[ "$ans" == "y" || "$ans" == "Y" ]]
}

echo "== 1. Stop and disable the service =="
if systemctl list-unit-files | grep -q '^ai-task-bridge.service'; then
  systemctl stop ai-task-bridge.service || true
  systemctl disable ai-task-bridge.service || true
  rm -f /etc/systemd/system/ai-task-bridge.service
  systemctl daemon-reload
fi

echo "== 2. Remove the binaries =="
rm -f /usr/bin/ai-task-bridge /usr/bin/ai-task-bridge-cli

echo "== 3. Remove the configuration =="
if [[ -f /etc/ai-task-bridge/config.yaml ]]; then
  if confirm "Delete the configuration directory /etc/ai-task-bridge?"; then
    rm -rf /etc/ai-task-bridge
  else
    echo "keeping the configuration"
  fi
fi

if [[ $PURGE -eq 1 ]]; then
  echo "== 4. Delete data (--purge) =="
  if confirm "Delete the database, /srv/ai-task-exchange, and backups? This cannot be undone."; then
    rm -rf /var/lib/ai-task-bridge /srv/ai-task-exchange /var/backups/ai-task-bridge
    rm -f /etc/credstore.encrypted/gitea_token
    echo "data deleted"
  fi
  echo "== 5. Remove the system user =="
  if id ai-task-bridge &>/dev/null; then
    userdel ai-task-bridge || true
  fi
else
  echo "== 4. User data was kept =="
  echo "DB:    /var/lib/ai-task-bridge/"
  echo "Artifacts: /srv/ai-task-exchange/"
  echo "To remove everything: sudo $0 --purge"
fi

echo "Uninstall complete"
