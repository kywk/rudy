#!/usr/bin/env bash
# RU-20：以真實 Corgi Gateway、PostgreSQL 與 Redis 驗收 Rudy，執行完清除自己的容器。
# bash scripts/isolated.sh RU-20 <批號> bash tests/gateway/run.sh <Corgi 路徑> <完整提交> [go test 引數…]
# 需要 Docker（本機 socket）、openssl、python3。GATEWAY_GO 指定 Go 1.27.5，SDK_GO 指定 Go 1.26。
set -euo pipefail
umask 077
root=$(cd "${RUDY_TEST_ROOT:?請透過 scripts/isolated.sh 執行}" && pwd -P)
if [[ ${root%/*} != "$HOME/workspace/tests/rudy/RU-20" ]]; then
    echo "請使用 RU-20 下的隔離目錄" >&2
    exit 1
fi
if [[ $# -lt 2 || ! $2 =~ ^[0-9a-f]{40}$ ]]; then
    echo "請提供 Corgi 路徑與 40 位完整提交雜湊" >&2
    exit 2
fi
repo=$(cd "$1" && pwd -P)
rev=$2
shift 2
here=$(cd "$(dirname "$0")" && pwd -P)
rudy=$(cd "$here/../.." && pwd -P)
gateway_go=${GATEWAY_GO:-$HOME/go/pkg/mod/golang.org/toolchain@v0.0.1-go1.27.5.darwin-arm64/bin/go}
sdk_go=${SDK_GO:-go}
export GOTOOLCHAIN=local GOWORK=off GOTELEMETRYDIR="$root/tmp/telemetry"
[[ $("$sdk_go" env GOVERSION) == go1.26.* ]] || { echo "測試需要 Go 1.26" >&2; exit 1; }
socket=$(docker context inspect --format '{{.Endpoints.docker.Host}}')
[[ ${DOCKER_HOST:-$socket} == unix://* ]] || { echo "只接受本機 Docker" >&2; exit 1; }
[[ $(git -C "$repo" rev-parse --verify "$rev^{commit}") == "$rev" ]] || { echo "找不到指定提交" >&2; exit 1; }

work=$(mktemp -d "$root/run.XXXXXXXX")
name="rudy-ru20-${work##*.}"
mkdir -p "$work/src" "$work/docker/postgres" "$work/docker/redis" "$work/log"
pids=()
containers=()
cleanup() {
    local status=$? id pid
    trap - EXIT INT TERM
    for pid in ${pids[@]+"${pids[@]}"}; do kill -TERM "$pid" 2>/dev/null || true; wait "$pid" 2>/dev/null || true; done
    for id in ${containers[@]+"${containers[@]}"}; do docker rm -f -v "$id" >/dev/null || echo "清理失敗：容器 $id" >&2; done
    # 保留日誌，清除資料庫、原始碼副本與執行檔。
    rm -rf -- "$work/docker" "$work/src" "$work/gateway"
    echo "清理：已移除容器 ${containers[*]:-無}，日誌保留於 $work/log"
    echo "名稱為 $name 的剩餘容器：$(docker ps -aq --filter "name=$name" | wc -l | tr -d ' ')"
    exit "$status"
}
trap cleanup EXIT
trap 'exit 130' INT TERM

git -C "$repo" archive --format=tar "$rev" | tar -xf - -C "$work/src"
echo "Corgi=$rev sdks/go=$(git -C "$repo" rev-parse "$rev:sdks/go")"
echo "Rudy=$(git -C "$rudy" rev-parse HEAD) 未提交檔案=$(git -C "$rudy" status --porcelain | wc -l | tr -d ' ')"
echo "Gateway 工具鏈：$("$gateway_go" version)"
echo "測試工具鏈：$("$sdk_go" version)"
echo "Rudy 使用的 SDK：$(cd "$rudy" && "$sdk_go" list -mod=readonly -m github.com/kywk/corgi/sdks/go github.com/a2aproject/a2a-go/v2 | tr '\n' ' ')"
(cd "$work/src" && GOFLAGS=-mod=readonly GOSUMDB=off \
    GOPROXY="file://$HOME/go/pkg/mod/cache/download,https://proxy.golang.org" \
    "$gateway_go" build -o "$work/gateway" ./cmd/corgi-gateway)

export POSTGRES_PASSWORD
POSTGRES_PASSWORD=$(openssl rand -hex 24)
containers+=("$name-pg")
docker run -d --pull=never --name "$name-pg" -e POSTGRES_PASSWORD -p 127.0.0.1::5432 \
    --mount "type=bind,source=$work/docker/postgres,target=/var/lib/postgresql/data" \
    "${POSTGRES_IMAGE:-postgres:17-alpine}" >/dev/null
containers+=("$name-redis")
docker run -d --pull=never --name "$name-redis" -p 127.0.0.1::6379 \
    --mount "type=bind,source=$work/docker/redis,target=/data" "${REDIS_IMAGE:-redis:7-alpine}" >/dev/null
check_mount() {
    local actual
    actual=$(docker inspect --format '{{range .Mounts}}{{println .Type .Source .Destination}}{{end}}' "$1")
    [[ $actual == "bind $2 $3" ]] || { echo "掛載不符：$1 $actual" >&2; exit 1; }
    echo "掛載：$1 $actual"
    docker inspect --format '埠：{{json .NetworkSettings.Ports}}' "$1"
    docker inspect --format '映像：{{.Config.Image}} {{.Image}}' "$1"
}
check_mount "$name-pg" "$work/docker/postgres" /var/lib/postgresql/data
check_mount "$name-redis" "$work/docker/redis" /data
ready=
for _ in {1..120}; do
    if docker exec "$name-pg" pg_isready -h 127.0.0.1 -U postgres >/dev/null; then ready=1; break; fi
    sleep 0.5
done
[[ $ready ]] || { echo "PostgreSQL 未就緒" >&2; exit 1; }
pg_addr=$(docker port "$name-pg" 5432/tcp)
redis_addr=$(docker port "$name-redis" 6379/tcp)

# Flyway 共用 PostgreSQL 的網路，不需要經過主機。
export FLYWAY_URL=jdbc:postgresql://127.0.0.1:5432/postgres FLYWAY_USER=postgres FLYWAY_PASSWORD="$POSTGRES_PASSWORD"
containers+=("$name-flyway")
docker run --pull=never --name "$name-flyway" --network "container:$name-pg" \
    -e FLYWAY_URL -e FLYWAY_USER -e FLYWAY_PASSWORD \
    --mount "type=bind,source=$work/src/db/migrations,target=/flyway/sql,readonly" \
    --mount "type=bind,source=$work/src/db/flyway.toml,target=/flyway/conf/flyway.toml,readonly" \
    "${FLYWAY_IMAGE:-flyway/flyway:13.13.0}" -configFiles=/flyway/conf/flyway.toml \
    -locations=filesystem:/flyway/sql migrate validate >"$work/log/flyway.log" 2>&1 ||
    { cat "$work/log/flyway.log" >&2; exit 1; }

read -r gw_port proxy_port reviewer_port < <(python3 -I -c '
import socket
s=[socket.socket() for _ in range(3)]
for x in s: x.bind(("127.0.0.1",0))
print(*[x.getsockname()[1] for x in s])')

export GATEWAY_DATABASE_URL="postgres://postgres:$POSTGRES_PASSWORD@$pg_addr/postgres?sslmode=disable"
export GATEWAY_REDIS_ADDRS="$redis_addr"
export GATEWAY_ENCRYPTION_KEY GATEWAY_SIGNING_SEED GATEWAY_ADMIN_TOKEN
GATEWAY_ENCRYPTION_KEY=$(openssl rand -base64 32)
GATEWAY_SIGNING_SEED=$(openssl rand -base64 32)
GATEWAY_ADMIN_TOKEN=$(openssl rand -hex 24)
"$work/gateway" create-admin --user author --workspace ru20 >"$work/log/create-admin.log" 2>&1 ||
    { cat "$work/log/create-admin.log" >&2; exit 1; }

# start <名稱> <管理者> <監聽埠> <公開埠> [模式]
start() {
    GATEWAY_ADMIN_USER=$2 GATEWAY_LISTEN=127.0.0.1:$3 GATEWAY_PUBLIC_URL=http://127.0.0.1:$4 \
        GATEWAY_SUBPROJECT_CREATORS=ac_ru20 GATEWAY_LOGIN_ACCOUNT_LIMIT=1000 GATEWAY_LOGIN_SOURCE_LIMIT=1000 \
        "$work/gateway" --mode="${5:-all}" >"$work/log/$1.log" 2>&1 &
    pids+=($!)
    for _ in {1..100}; do
        if grep -q "gateway started" "$work/log/$1.log"; then return; fi
        kill -0 "${pids[${#pids[@]}-1]}" 2>/dev/null || break
        sleep 0.1
    done
    cat "$work/log/$1.log" >&2
    exit 1
}
# 公開網址指向測試程序內的前端代理，由代理轉送到監聽埠，用來模擬回應遺失。
start gateway author "$gw_port" "$proxy_port"
# 發布覆核需要第二位管理者。部署 token 只能登入一個帳號，另起控制面供覆核者登入。
start reviewer reviewer "$reviewer_port" "$reviewer_port" control-plane

export RUDY_GATEWAY_LISTEN="127.0.0.1:$gw_port"
export RUDY_GATEWAY_PUBLIC="127.0.0.1:$proxy_port"
export RUDY_GATEWAY_REVIEWER="127.0.0.1:$reviewer_port"
export RUDY_GATEWAY_ADMIN_TOKEN="$GATEWAY_ADMIN_TOKEN"
export RUDY_GATEWAY_PG_CONTAINER="$name-pg"
unset POSTGRES_PASSWORD FLYWAY_URL FLYWAY_USER FLYWAY_PASSWORD
cd "$rudy"
status=0
if [[ $# == 0 ]]; then set -- -v; fi
"$sdk_go" test -mod=readonly -count=1 -p 1 -parallel 1 ./tests/gateway/ "$@" 2>&1 | tee "$work/log/test.log" || status=$?
exit "$status"
