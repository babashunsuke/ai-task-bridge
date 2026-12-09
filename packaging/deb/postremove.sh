#!/bin/sh
# postrm: runs after the package is removed
#
# Note: `set -e` stays enabled, but each removal is tolerant so that a missing
# file or a permission error never makes `apt purge` fail.

set -e

case "$1" in
  purge)
    # User data is deleted only on purge.
    rm -rf /var/lib/ai-task-bridge || true
    rm -rf /var/backups/ai-task-bridge || true
    rm -rf /srv/ai-task-exchange || true
    rm -f /etc/credstore.encrypted/gitea_token || true
    # The configuration is created by postinst (not dpkg-managed); purge removes it.
    rm -rf /etc/ai-task-bridge || true
    if getent passwd ai-task-bridge >/dev/null 2>&1; then
      deluser --system ai-task-bridge >/dev/null 2>&1 || true
    fi
    ;;
  remove)
    # On remove, keep both data and configuration so a reinstall picks them up.
    :
    ;;
esac

exit 0
