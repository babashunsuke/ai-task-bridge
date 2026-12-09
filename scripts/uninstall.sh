#!/usr/bin/env bash
# AI Task Bridge アンインストールスクリプト
# 既定ではユーザーデータ(DB・成果物・設定)を削除しません。
set -euo pipefail

PURGE=0
ASSUME_YES=0
for arg in "$@"; do
  case "$arg" in
    --purge) PURGE=1 ;;
    -y|--yes) ASSUME_YES=1 ;;
    -h|--help)
      echo "使い方: $0 [--purge] [-y]"
      echo "  --purge  データ(DB・成果物・バックアップ)も削除する"
      echo "  -y       確認プロンプトを省略する"
      exit 0
      ;;
    *) echo "不明な引数: $arg" >&2; exit 1 ;;
  esac
done

if [[ $EUID -ne 0 ]]; then
  echo "root で実行してください (sudo $0)" >&2
  exit 1
fi

confirm() {
  if [[ $ASSUME_YES -eq 1 ]]; then return 0; fi
  read -r -p "$1 [y/N] " ans
  [[ "$ans" == "y" || "$ans" == "Y" ]]
}

echo "== 1. サービスの停止・無効化 =="
if systemctl list-unit-files | grep -q '^ai-task-bridge.service'; then
  systemctl stop ai-task-bridge.service || true
  systemctl disable ai-task-bridge.service || true
  rm -f /etc/systemd/system/ai-task-bridge.service
  systemctl daemon-reload
fi

echo "== 2. 実行ファイルの削除 =="
rm -f /usr/local/bin/ai-task-bridge /usr/local/bin/ai-task-bridge-cli

echo "== 3. 設定の削除 =="
if [[ -f /etc/ai-task-bridge/config.yaml ]]; then
  if confirm "設定ファイル /etc/ai-task-bridge を削除しますか?"; then
    rm -rf /etc/ai-task-bridge
  else
    echo "設定を保持します"
  fi
fi

if [[ $PURGE -eq 1 ]]; then
  echo "== 4. データの削除 (--purge) =="
  if confirm "DB /var/lib/ai-task-bridge, 成果物 /srv/ai-task-exchange, バックアップを削除しますか? この操作は取り消せません"; then
    rm -rf /var/lib/ai-task-bridge /srv/ai-task-exchange /var/backups/ai-task-bridge
    rm -f /etc/credstore.encrypted/gitea_token
    echo "データを削除しました"
  fi
  echo "== 5. システムユーザーの削除 =="
  if id ai-task-bridge &>/dev/null; then
    userdel ai-task-bridge || true
  fi
else
  echo "== 4. ユーザーデータは保持しました =="
  echo "DB:    /var/lib/ai-task-bridge/"
  echo "成果物: /srv/ai-task-exchange/"
  echo "完全に削除する場合: sudo $0 --purge"
fi

echo "アンインストール完了"
