#!/usr/bin/env bash
# NanJ-Sync ワンコマンドセットアップ (Linux / Mac)
#
# やること:
#   1. Docker が入っとるか・動いとるか確認する
#   2. .env が無ければ .env.example から作って、ID/パスワードを聞く
#   3. docker compose up -d --build で起動する
#   4. 起きるまで待って、ChMate の接続先と WebUI の URL を表示する
#
# Docker Desktop 自体のインストールはこのスクリプトではやらへん。
# 入ってへんかったら公式ページから入れてから、もう一回このスクリプトを走らせること。
#   https://www.docker.com/products/docker-desktop/
#
# 使い方: production フォルダで ./setup.sh (実行権限が無ければ bash setup.sh)
# .env が既にある場合は、ID/パスワードは上書きせえへん。
# 空か .env.example と同じ値のままのときだけ聞き直す。

set -euo pipefail

cd "$(dirname "$0")"

DOCKER_URL="https://www.docker.com/products/docker-desktop/"
HEALTH_URL="http://127.0.0.1:8081/healthz"

fail() { echo "あかんかったわ: $*" >&2; exit 1; }

# --- 1. Docker の確認 ---
if ! command -v docker >/dev/null 2>&1; then
  cat >&2 <<EOF
Docker が見つからへんかったわ。
Docker Desktop を公式ページからインストールしてから、もう一回 setup.sh を走らせてな。
  $DOCKER_URL
EOF
  exit 1
fi
if ! docker info >/dev/null 2>&1; then
  echo "Docker は入っとるけど、デーモンが動いてへんみたいや。Docker Desktop を起動してから、もう一回 setup.sh を走らせてな。" >&2
  exit 1
fi
if ! docker compose version >/dev/null 2>&1; then
  echo "docker compose が使えへんかったわ。Docker Desktop を新しいものに更新してから、もう一回 setup.sh を走らせてな。" >&2
  exit 1
fi

# --- 2. .env の準備 ---
# .env.example の値を雛形として読む。雛形と同じ値のままやと「未設定」とみなす。
template_value() { # $1=キー
  local key="$1" line value
  line=$(grep -m1 "^${key}=" .env.example 2>/dev/null || true)
  value="${line#*=}"
  printf '%s' "${value%$'\r'}"
}

env_value() { # $1=キー
  local key="$1" line value
  [ -f .env ] || { printf '%s' ""; return; }
  line=$(grep -m1 "^${key}=" .env 2>/dev/null || true)
  value="${line#*=}"
  printf '%s' "${value%$'\r'}"
}

# $1=キー $2=値 : コメントや他の行はそのまま、該当行だけ書き換える。無ければ末尾に追加する。
set_env_value() {
  local key="$1" value="$2" tmp found=0
  tmp=$(mktemp)
  if [ -f .env ]; then
    while IFS= read -r line || [ -n "$line" ]; do
      case "$line" in
        "${key}="*) printf '%s=%s\n' "$key" "$value" >> "$tmp"; found=1 ;;
        *) printf '%s\n' "$line" >> "$tmp" ;;
      esac
    done < .env
  fi
  if [ "$found" -eq 0 ]; then
    printf '%s=%s\n' "$key" "$value" >> "$tmp"
  fi
  mv "$tmp" .env
}

if [ ! -f .env ]; then
  [ -f .env.example ] || fail ".env.example が見つからへんわ。このスクリプトは production フォルダで走らせること（.env.example と同じフォルダや）。"
  cp .env.example .env
  echo ".env を作ったで（.env.example からコピーした）。"
fi

# ユーザー名の決まり: 英数字と _ - のみ、32文字まで、先頭は英数字
# （サーバー側の決まりと同じや。ここで弾いとかんと、起動してから落ちる）
valid_user() {
  [ -n "$1" ] || return 1
  [ "${#1}" -le 32 ] || return 1
  case "$1" in
    *[!A-Za-z0-9_-]*) return 1 ;;
  esac
  case "$1" in
    [A-Za-z0-9]*) return 0 ;;
    *) return 1 ;;
  esac
}

user=$(env_value MONASYNC_USER)
pass=$(env_value MONASYNC_PASSWORD)
template_user=$(template_value MONASYNC_USER)
template_pass=$(template_value MONASYNC_PASSWORD)

if [ -z "$user" ] || [ "$user" = "$template_user" ] || [ -z "$pass" ] || [ "$pass" = "$template_pass" ]; then
  echo ""
  echo "サーバーと ChMate で使う ID とパスワードを決めるで。"
  echo "本家 Sync2ch のパスワードとは別の、新しいものにすること。"
fi

if [ -z "$user" ] || [ "$user" = "$template_user" ]; then
  while :; do
    printf 'ID (英数字と _ - のみ、32文字まで、先頭は英数字): '
    IFS= read -r user || fail "入力が読めへんかったわ"
    if valid_user "$user"; then break; fi
    echo "その ID は使えへんわ。英数字と _ - のみ、32文字まで、先頭は英数字で決め直してな。"
  done
  set_env_value MONASYNC_USER "$user"
fi

if [ -z "$pass" ] || [ "$pass" = "$template_pass" ]; then
  while :; do
    printf 'パスワード (入力しても画面には出えへん): '
    IFS= read -rs pass || fail "入力が読めへんかったわ"
    echo ""
    [ -n "$pass" ] && break
    echo "パスワードが空やとあかんわ。もう一回入れてな。"
  done
  set_env_value MONASYNC_PASSWORD "$pass"
  echo "ID とパスワードを .env に書いたで。"
fi

# --- 3. 起動 ---
echo ""
echo "サーバーを起動するで（初回は Go のビルドが走るから数分かかる）。"
docker compose up -d --build

# --- 4. 起きるまで待つ ---
echo "起動を待っとるで…"
ready=0
if command -v curl >/dev/null 2>&1; then
  for _ in $(seq 1 45); do
    if curl -fsS --max-time 2 "$HEALTH_URL" >/dev/null 2>&1; then ready=1; break; fi
    sleep 2
  done
else
  # curl が無ければ、コンテナが動いとることだけ見る
  sleep 10
  if [ "$(docker inspect -f '{{.State.Running}}' nanjsync 2>/dev/null)" = "true" ]; then ready=1; fi
fi
if [ "$ready" -eq 0 ]; then
  echo "サーバーが起きてこへんかったわ。ログを見てな: docker logs nanjsync" >&2
  exit 1
fi

# --- 5. 接続先の表示 ---
lan_ip=""
if command -v hostname >/dev/null 2>&1; then
  lan_ip=$(hostname -I 2>/dev/null | awk '{print $1}')
fi
if [ -z "$lan_ip" ] && command -v ip >/dev/null 2>&1; then
  lan_ip=$(ip route get 1.1.1.1 2>/dev/null | awk '/src/ {for(i=1;i<=NF;i++) if($i=="src") print $(i+1)}')
fi
if [ -z "$lan_ip" ] && command -v ipconfig >/dev/null 2>&1; then
  lan_ip=$(ipconfig getifaddr en0 2>/dev/null)
fi
ip_note=""
if [ -z "$lan_ip" ]; then
  lan_ip="localhost"
  ip_note="（LAN の IP が取れへんかったから localhost で表示しとる。スマホの ChMate から繋ぐときは、このマシンの LAN の IP アドレスに置き換えてな）"
fi

cat <<EOF

起動したで。ここから使えるわ。

  WebUI（管理画面）: http://$lan_ip:8081/
  ChMate の Sync2ch 設定:
    サーバー URL: http://$lan_ip:8081/api/sync
    ID / パスワード: .env に書いたもの
  $ip_note
  注意: 接続先は必ず /api/sync を使うこと。/api/sync3 は ChMate が
  取り込めへん（お気に入りが全消えする）。

次にやること:
  1. 接続先を変える前に、使う全端末で ChMate のバックアップを取ること。
     （この手順は省略禁止や）
  2. まず1台の ChMate だけ接続先を変えて、同期を2回する。
     お気に入りが消えてへんことを確認してから、他の端末を繋ぐこと。
  3. 止めるときは docker compose stop、もう一回起動するときは
     docker compose up -d（この setup.sh をもう一回走らせてもええ）。
EOF
