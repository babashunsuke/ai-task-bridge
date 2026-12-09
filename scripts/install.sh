#!/usr/bin/env bash
# AI Task Bridge install script (Ubuntu 24.04/26.04, amd64)
# Creates only a dedicated user and directories so existing services are untouched.
set -euo pipefail

SERVICE_USER="ai-task-bridge"
BIN_SRC="${1:-./bin/ai-task-bridge}"
CLI_SRC="${2:-./bin/ai-task-bridge-cli}"
CONFIG_SRC="${3:-./configs/config.yaml.example}"

if [[ $EUID -ne 0 ]]; then
  echo "run this as root (sudo $0)" >&2
  exit 1
fi

echo "== 1. Check the binaries =="
for f in "$BIN_SRC" "$CLI_SRC"; do
  [[ -x "$f" ]] || { echo "$f is missing or not executable. Run make build first." >&2; exit 1; }
done

echo "== 2. Create the system user =="
if ! id "$SERVICE_USER" &>/dev/null; then
  useradd --system --no-create-home --home-dir /var/lib/ai-task-bridge \
    --shell /usr/sbin/nologin "$SERVICE_USER"
  echo "created user $SERVICE_USER"
else
  echo "user $SERVICE_USER already exists"
fi

echo "== 3. Create directories =="
install -d -m 0750 -o "$SERVICE_USER" -g "$SERVICE_USER" /var/lib/ai-task-bridge
install -d -m 0750 -o "$SERVICE_USER" -g "$SERVICE_USER" /srv/ai-task-exchange
install -d -m 0750 -o "$SERVICE_USER" -g "$SERVICE_USER" /var/backups/ai-task-bridge
install -d -m 0750 -o root -g "$SERVICE_USER" /etc/ai-task-bridge
install -d -m 0700 -o root -g root /etc/credstore.encrypted

echo "== 4. Install the binaries =="
install -m 0755 -o root -g root "$BIN_SRC" /usr/bin/ai-task-bridge
install -m 0755 -o root -g root "$CLI_SRC" /usr/bin/ai-task-bridge-cli
install -d -m 0755 /usr/share/doc/ai-task-bridge
install -m 0644 README.md /usr/share/doc/ai-task-bridge/README.md
cp -r docs /usr/share/doc/ai-task-bridge/

echo "== 5. Install the configuration =="
if [[ -f /etc/ai-task-bridge/config.yaml ]]; then
  echo "keeping the existing configuration: /etc/ai-task-bridge/config.yaml"
else
  install -m 0640 -o root -g "$SERVICE_USER" "$CONFIG_SRC" /etc/ai-task-bridge/config.yaml
  echo "installed the sample configuration. Edit it for your environment."
fi

echo "== 6. Install the systemd unit =="
install -m 0644 deploy/systemd/ai-task-bridge.service /etc/systemd/system/ai-task-bridge.service
systemctl daemon-reload

echo "== 7. Initialise the database =="
if command -v setpriv &>/dev/null; then
  setpriv --reuid="$SERVICE_USER" --regid="$SERVICE_USER" --clear-groups \
    /usr/bin/ai-task-bridge-cli --config /etc/ai-task-bridge/config.yaml db migrate
else
  sudo -u "$SERVICE_USER" /usr/bin/ai-task-bridge-cli \
    --config /etc/ai-task-bridge/config.yaml db migrate
fi

echo "== 8. Register agents (optional) =="
cat <<'EOF'
Register agents as follows (the token is printed once; store it securely):

  sudo ai-task-bridge-cli --config /etc/ai-task-bridge/config.yaml \
    agent add --id ado-agent --name ADOã¨ã¼ã¸ã§ã³ã --role requester --projects sample-product
  sudo ai-task-bridge-cli --config /etc/ai-task-bridge/config.yaml \
    agent add --id sample-worker-agent --name SampleWorker --role worker \
    --projects sample-product --types bug-reproduction,code-analysis

Register the Gitea token as an encrypted credential:

  echo -n '<TOKEN>' | sudo systemd-creds encrypt --name=gitea_token \
    --with-key=host+tpm2 /dev/stdin /etc/credstore.encrypted/gitea_token
  # If TPM2 is unavailable, use --with-key=host
EOF

echo "== 9. Enable the service =="
systemctl enable ai-task-bridge.service
echo
echo "Installation complete. Start the service with:"
echo "  sudo systemctl start ai-task-bridge"
echo "  sudo systemctl status ai-task-bridge"
echo "  curl http://127.0.0.1:8140/healthz"
