#!/usr/bin/env bash
# SDK_GO 可指定本機 Go 1.26 執行檔。
# bash scripts/isolated.sh RU-13 p1-1223 bash tests/ru13/check.sh <Corgi 路徑> <完整提交>
set -euo pipefail
root=$(cd "${RUDY_TEST_ROOT:?請透過 scripts/isolated.sh 執行}" && pwd -P)
if [[ ${root%/*} != "$HOME/workspace/tests/rudy/RU-13" || ! ${root##*/} =~ ^[A-Za-z0-9_-]+$ ]]; then
    echo "請使用 RU-13 下的合法批號隔離目錄" >&2
    exit 1
fi
if [[ $# != 2 || ! $2 =~ ^[0-9a-f]{40}$ ]]; then
    echo "請提供本機 Corgi 路徑及 40 位完整提交雜湊" >&2
    exit 2
fi
repo=$(cd "$1" && pwd -P)
rev=$2
export GIT_NO_REPLACE_OBJECTS=1 GIT_NO_LAZY_FETCH=1 GIT_ALLOW_PROTOCOL=file
export GOPROXY=off GOSUMDB=off GOVCS='*:off' GOTOOLCHAIN=local GOWORK=off GOTELEMETRYDIR="$root/tmp/telemetry"
sdk_go=${SDK_GO:-go}
version=$("$sdk_go" env GOVERSION)
if [[ $version != go1.26.* ]]; then
    echo "需要 Go 1.26，實際為 $version" >&2
    exit 1
fi
if [[ $(git -C "$repo" rev-parse --verify "$rev^{commit}") != "$rev" ]]; then
    echo "找不到指定的本機提交" >&2
    exit 1
fi
tree=$(git -C "$repo" rev-parse --verify "$rev:sdks/go")
echo "$version Corgi=$rev sdks/go=$tree"
probe=$(mktemp -d "$root/consumer.XXXXXXXX")
git -C "$repo" archive --format=tar "$rev" sdks/go | tar -xf - -C "$probe"
here=$(dirname "$0")
cp "$here/testdata/contracts_test.go" "$probe/"
# P0 案例固定在舊提交，仍使用當時的模組路徑。
sed 's#github.com/whippet/corgi/sdks/go#github.com/kywk/corgi/sdks/go#' "$here/../p0/sdk-source/testdata/replay_test.go" > "$probe/replay_test.go"
cd "$probe"
cat > go.mod <<'MOD'
module example.invalid/consumer

go 1.26.0

require github.com/kywk/corgi/sdks/go v0.0.0
replace github.com/kywk/corgi/sdks/go => ./sdks/go
MOD
"$sdk_go" test -mod=readonly -count=1 -v . -args -single-create
