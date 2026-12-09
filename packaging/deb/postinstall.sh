#!/bin/sh
# postinst: runs after the package is unpacked/configured.
#
# Configuration policy:
#   /etc/ai-task-bridge/config.yaml is created ONLY when it does not exist and is
#   never overwritten on upgrade (it is intentionally not a dpkg conffile).
#   Templates always ship the latest version under /usr/share/doc/ai-task-bridge/examples/.
set -e

CONF_DIR=/etc/ai-task-bridge
CONF="$CONF_DIR/config.yaml"
TEMPLATE_DIR=/usr/share/doc/ai-task-bridge/examples
TEMPLATE="$TEMPLATE_DIR/config.yaml.example"

notify() {
    echo "ai-task-bridge: $*" >&2
}

case "$1" in
  configure)
    # --- Dedicated system user (skipped when it already exists) ---
    if ! getent passwd ai-task-bridge >/dev/null 2>&1; then
      if ! adduser --system --group --no-create-home \
        --home /var/lib/ai-task-bridge \
        --shell /usr/sbin/nologin \
        --quiet ai-task-bridge; then
        echo "ai-task-bridge: failed to create the system user" >&2
        exit 1
      fi
    fi

    # --- Directories and permissions ---
    install -d -m 0750 -o ai-task-bridge -g ai-task-bridge /var/lib/ai-task-bridge
    install -d -m 0750 -o ai-task-bridge -g ai-task-bridge /srv/ai-task-exchange
    install -d -m 0750 -o ai-task-bridge -g ai-task-bridge /var/backups/ai-task-bridge
    install -d -m 0750 -o root -g ai-task-bridge "$CONF_DIR"
    install -d -m 0700 -o root -g root /etc/credstore.encrypted

    # --- Configuration: create only when missing ---
    if [ ! -f "$CONF" ]; then
      if [ -f "$TEMPLATE" ]; then
        install -m 0640 -o root -g ai-task-bridge "$TEMPLATE" "$CONF"
        notify "created the configuration file: $CONF"
        notify "Edit it for your environment, then run 'systemctl start ai-task-bridge'."
      else
        notify "cannot create the configuration: template $TEMPLATE is missing"
      fi
    else
      # Never modify an existing configuration; only repair ownership/mode.
      chown root:ai-task-bridge "$CONF" 2>/dev/null || true
      chmod 0640 "$CONF" 2>/dev/null || true

      # Tell the administrator when a newer template is available.
      # (The configuration itself is not rewritten.)
      if [ -f "$TEMPLATE" ] && ! cmp -s "$TEMPLATE" "$CONF"; then
        notify "kept the existing configuration (not overwritten): $CONF"
        notify "template for this version: $TEMPLATE"
        notify "to compare: diff -u \"$CONF\" \"$TEMPLATE\""
        notify "if options changed in this version, 'config validate' may report errors."
      fi
    fi

    # --- Database initialisation (migrations only; existing data is untouched) ---
    if [ -x /usr/bin/ai-task-bridge-cli ] && [ -f "$CONF" ]; then
      if command -v setpriv >/dev/null 2>&1; then
        run_migrate() {
          setpriv --reuid=ai-task-bridge --regid=ai-task-bridge --clear-groups \
            /usr/bin/ai-task-bridge-cli --config "$CONF" db migrate
        }
      else
        run_migrate() {
          su -s /bin/sh -c \
            "/usr/bin/ai-task-bridge-cli --config $CONF db migrate" ai-task-bridge
        }
      fi
      if ! migrate_out=$(run_migrate 2>&1); then
        notify "database initialisation failed:"
        echo "$migrate_out" | head -10 | sed 's/^/  /' >&2
        notify "fix the cause, then run: sudo ai-task-bridge-cli --config $CONF db migrate"
      fi
    fi

    # --- Enable the service (starting it is left to the administrator) ---
    if command -v systemctl >/dev/null 2>&1; then
      systemctl daemon-reload >/dev/null 2>&1 || true
      systemctl enable ai-task-bridge.service >/dev/null 2>&1 || true
    fi
    ;;
  abort-upgrade|abort-remove|abort-deconfigure)
    ;;
esac

exit 0
