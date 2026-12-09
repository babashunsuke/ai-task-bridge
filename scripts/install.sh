#!/usr/bin/env bash
# AI Task Bridge インストールスクリプト (Ubuntu 24.04/26.04, amd64)
# 既存サービスに影響を与えないよう、専用ユーザー・専用ディレクトリのみを作成します。
set -euo pipefail

SERVICE_USER="ai-task-bridge"
BIN_SRC="${1:-./bin/ai-task-bridge}"
CLI_SRC="${2:-./bin/ai-task-bridge-cli}"
CONFIG_SRC="${3:-./configs/config.yaml.example}"

if [[ $EUID -ne 0 ]]; then
  echo "root で実行してください (sudo $0)" >&2
  exit 1
fi

echo "== 1. バイナリの確認 =="
for f in "$BIN_SRC" "$CLI_SRC"; do
  [[ -x "$f" ]] || { echo "$f が見つからないか実行できません。先に make build を実行してください。" >&2; exit 1; }
done

echo "== 2. 専用ユーザーの作成 =="
if ! id "$SERVICE_USER" &>/dev/null; then
  useradd --system --no-create-home --home-dir /var/lib/ai-task-bridge \
    --shell /usr/sbin/nologin "$SERVICE_USER"
  echo "ユーザー $SERVICE_USER を作成しました"
else
  echo "ユーザー $SERVICE_USER は既に存在します"
fi

echo "== 3. ディレクトリの作成 =="
install -d -m 0750 -o "$SERVICE_USER" -g "$SERVICE_USER" /var/lib/ai-task-bridge
install -d -m 0750 -o "$SERVICE_USER" -g "$SERVICE_USER" /srv/ai-task-exchange
install -d -m 0750 -o "$SERVICE_USER" -g "$SERVICE_USER" /var/backups/ai-task-bridge
install -d -m 0750 -o root -g "$SERVICE_USER" /etc/ai-task-bridge
install -d -m 0700 -o root -g root /etc/credstore.encrypted

echo "== 4. 実行ファイルの配置 =="
install -m 0755 -o root -g root "$BIN_SRC" /usr/bin/ai-task-bridge
install -m 0755 -o root -g root "$CLI_SRC" /usr/bin/ai-task-bridge-cli
install -d -m 0755 /usr/share/doc/ai-task-bridge
install -m 0644 README.md /usr/share/doc/ai-task-bridge/README.md
cp -r docs /usr/share/doc/ai-task-bridge/

echo "== 5. 設定ファイルの配置 =="
if [[ -f /etc/ai-task-bridge/config.yaml ]]; then
  echo "既存の設定を保持します: /etc/ai-task-bridge/config.yaml"
else
  install -m 0640 -o root -g "$SERVICE_USER" "$CONFIG_SRC" /etc/ai-task-bridge/config.yaml
  echo "サンプル設定を配置しました。環境に合わせて編集してください。"
fi

echo "== 6. systemd ユニットの配置 =="
install -m 0644 deploy/systemd/ai-task-bridge.service /etc/systemd/system/ai-task-bridge.service
systemctl daemon-reload

echo "== 7. DB の初期化 =="
if command -v setpriv &>/dev/null; then
  setpriv --reuid="$SERVICE_USER" --regid="$SERVICE_USER" --clear-groups \
    /usr/bin/ai-task-bridge-cli --config /etc/ai-task-bridge/config.yaml db migrate
else
  sudo -u "$SERVICE_USER" /usr/bin/ai-task-bridge-cli \
    --config /etc/ai-task-bridge/config.yaml db migrate
fi

echo "== 8. エージェントの登録(任意) =="
cat <<'EOF'
エージェントは以下のように登録します(トークンが表示されます。安全に保管してください):

  sudo ai-task-bridge-cli --config /etc/ai-task-bridge/config.yaml \
    agent add --id ado-agent --name ADOã¨ã¼ã¸ã§ã³ã --role requester --projects sample-product
  sudo ai-task-bridge-cli --config /etc/ai-task-bridge/config.yaml \
    agent add --id sample-worker-agent --name SampleWorker --role worker \
    --projects sample-product --types bug-reproduction,code-analysis

Gitea トークンは暗号化 Credentials として登録してください:

  echo -n '<TOKEN>' | sudo systemd-creds encrypt --name=gitea_token \
    --with-key=host+tpm2 /dev/stdin /etc/credstore.encrypted/gitea_token
  # TPM2 が使えない場合は --with-key=host を使う
EOF

echo "== 9. サービス有効化 =="
systemctl enable ai-task-bridge.service
echo
echo "インストール完了。以下で起動してください:"
echo "  sudo systemctl start ai-task-bridge"
echo "  sudo systemctl status ai-task-bridge"
echo "  curl http://127.0.0.1:8080/healthz"
