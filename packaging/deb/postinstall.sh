#!/bin/sh
# postinst: パッケージインストール後
#
# 設定ファイルの方針:
#   /etc/ai-task-bridge/config.yaml は「存在しないときだけ」生成し、
#   以後のアップグレードで絶対に上書きしない(dpkg 管理の conffile ではない)。
#   テンプレートは /usr/share/doc/ai-task-bridge/examples/ に常に最新版を置く。
set -e

CONF_DIR=/etc/ai-task-bridge
CONF="$CONF_DIR/config.yaml"
TEMPLATE_DIR=/usr/share/doc/ai-task-bridge/examples
TEMPLATE="$TEMPLATE_DIR/config.yaml.example"

notify() {
    # debconf が使えるなら画面にも出す(使えなくてもエラーにしない)
    if command -v db_input >/dev/null 2>&1; then :; fi
    echo "ai-task-bridge: $*" >&2
}

case "$1" in
  configure)
    # --- 専用システムユーザー(既存ならスキップ) ---
    if ! getent passwd ai-task-bridge >/dev/null 2>&1; then
      if ! adduser --system --group --no-create-home \
        --home /var/lib/ai-task-bridge \
        --shell /usr/sbin/nologin \
        --quiet ai-task-bridge; then
        echo "ai-task-bridge: システムユーザーの作成に失敗しました" >&2
        exit 1
      fi
    fi

    # --- ディレクトリとパーミッション ---
    install -d -m 0750 -o ai-task-bridge -g ai-task-bridge /var/lib/ai-task-bridge
    install -d -m 0750 -o ai-task-bridge -g ai-task-bridge /srv/ai-task-exchange
    install -d -m 0750 -o ai-task-bridge -g ai-task-bridge /var/backups/ai-task-bridge
    install -d -m 0750 -o root -g ai-task-bridge "$CONF_DIR"
    install -d -m 0700 -o root -g root /etc/credstore.encrypted

    # --- 設定ファイル: 存在しないときだけ生成する ---
    if [ ! -f "$CONF" ]; then
      if [ -f "$TEMPLATE" ]; then
        install -m 0640 -o root -g ai-task-bridge "$TEMPLATE" "$CONF"
        notify "設定ファイルを作成しました: $CONF"
        notify "環境に合わせて編集し、'systemctl start ai-task-bridge' で起動してください。"
      else
        notify "テンプレートが見つからないため設定を作成できません: $TEMPLATE"
      fi
    else
      # 既存設定は絶対に変更しない。壊れた権限だけは直す。
      chown root:ai-task-bridge "$CONF" 2>/dev/null || true
      chmod 0640 "$CONF" 2>/dev/null || true

      # テンプレートが更新されている場合は「新しい既定値があること」を通知する。
      # (設定を書き換えはしない)
      if [ -f "$TEMPLATE" ] && ! cmp -s "$TEMPLATE" "$CONF"; then
        notify "設定ファイルは既存のものを保持しています(上書きしていません): $CONF"
        notify "このバージョンの既定値を含むテンプレート: $TEMPLATE"
        notify "差分の確認例: diff -u \"$CONF\" \"$TEMPLATE\""
        notify "設定項目が変更された版では 'config validate' がエラーになる場合があります。"
      fi
    fi

    # --- データベースの初期化(既存 DB には触れない: マイグレーションのみ) ---
    if [ -x /usr/bin/ai-task-bridge-cli ] && [ -f "$CONF" ]; then
      if command -v setpriv >/dev/null 2>&1; then
        setpriv --reuid=ai-task-bridge --regid=ai-task-bridge --clear-groups \
          /usr/bin/ai-task-bridge-cli --config "$CONF" db migrate \
          >/dev/null 2>&1 || notify "データベースの初期化に失敗しました。'sudo ai-task-bridge-cli --config $CONF db migrate' を実行してください。"
      else
        su -s /bin/sh -c \
          "/usr/bin/ai-task-bridge-cli --config $CONF db migrate" \
          ai-task-bridge >/dev/null 2>&1 || notify "データベースの初期化に失敗しました。手動で 'db migrate' を実行してください。"
      fi
    fi

    # --- サービス有効化(起動は管理者が明示的に行う) ---
    if command -v systemctl >/dev/null 2>&1; then
      systemctl daemon-reload >/dev/null 2>&1 || true
      systemctl enable ai-task-bridge.service >/dev/null 2>&1 || true
    fi
    ;;
  abort-upgrade|abort-remove|abort-deconfigure)
    ;;
esac

exit 0
