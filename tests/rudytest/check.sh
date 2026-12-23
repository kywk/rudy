#!/usr/bin/env bash
# 外部消費端驗收：只匯入 rudytest，以 Corgi 官方 Go SDK 核對模擬 Gateway。
# bash scripts/isolated.sh RU-18 <批號> bash tests/rudytest/check.sh <Corgi 路徑> <完整提交>
# 相依模組須已在本批號的 GOMODCACHE（先執行 go mod download），或以 GOPROXY 指定來源。
# SDK_GO 可指定 Go 執行檔。
set -euo pipefail
root=$(cd "${RUDY_TEST_ROOT:?請透過 scripts/isolated.sh 執行}" && pwd -P)
if [[ ${root%/*} != "$HOME/workspace/tests/rudy/RU-18" || ! ${root##*/} =~ ^[A-Za-z0-9_-]+$ ]]; then
    echo "請使用 RU-18 下的合法批號隔離目錄" >&2
    exit 1
fi
if [[ $# != 2 || ! $2 =~ ^[0-9a-f]{40}$ ]]; then
    echo "請提供本機 Corgi 路徑及 40 位完整提交雜湊" >&2
    exit 2
fi
repo=$(cd "$1" && pwd -P)
rev=$2
export GIT_NO_REPLACE_OBJECTS=1 GIT_NO_LAZY_FETCH=1 GIT_ALLOW_PROTOCOL=file
export GOPROXY="${GOPROXY:-off}" GOSUMDB=off GOVCS='*:off' GOTOOLCHAIN=local GOWORK=off GOFLAGS="" GOTELEMETRYDIR="$root/tmp/telemetry"
sdk_go=${SDK_GO:-go}
version=$("$sdk_go" env GOVERSION)
if [[ $version != go1.26.* && $version != go1.27.* ]]; then
    echo "需要 Go 1.26 或 1.27，實際為 $version" >&2
    exit 1
fi
if [[ $(git -C "$repo" rev-parse --verify "$rev^{commit}") != "$rev" ]]; then
    echo "找不到指定的本機提交" >&2
    exit 1
fi
tree=$(git -C "$repo" rev-parse --verify "$rev:sdks/go")
echo "$version Corgi=$rev sdks/go=$tree"
here=$(cd "$(dirname "$0")" && pwd -P)
rudy=$(cd "$here/../.." && pwd -P)

# 封裝邊界：正式套件不引用 rudytest，SDK 不成為 Rudy 的相依。
deps=$(cd "$rudy" && "$sdk_go" list -mod=readonly -deps . ./model ./agent)
if grep -qx 'github.com/kywk/rudy/rudytest' <<<"$deps"; then
    echo "model、agent 或根套件引用了 rudytest" >&2
    exit 1
fi
deps=$(cd "$rudy" && "$sdk_go" list -mod=readonly -deps ./rudytest)
if grep -q 'github.com/whippet/' <<<"$deps" || grep -q 'github.com/whippet/' "$rudy/go.mod"; then
    echo "Corgi SDK 不得成為 Rudy 的相依" >&2
    exit 1
fi

probe=$(mktemp -d "$root/consumer.XXXXXXXX")
git -C "$repo" archive --format=tar "$rev" sdks/go | tar -xf - -C "$probe"
cp "$here/testdata/corgi_test.go" "$probe/"
cp "$rudy/go.sum" "$probe/go.sum"
cd "$probe"
cat > go.mod <<MOD
module example.invalid/consumer

go 1.26.0

require (
	github.com/kywk/rudy v0.0.0
	github.com/whippet/corgi/sdks/go v0.0.0
)

replace github.com/kywk/rudy => "$rudy"

replace github.com/whippet/corgi/sdks/go => ./sdks/go
MOD
"$sdk_go" test -mod=mod -race -count=1 -timeout=60s -v .
