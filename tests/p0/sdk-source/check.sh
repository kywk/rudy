#!/usr/bin/env bash
# 用本機 Git 物件取得指定版本並核對校驗碼，全程不走遠端。
set -euo pipefail
case "$(cd "${RUDY_TEST_ROOT:?請透過 scripts/isolated.sh 執行}" && pwd -P)" in
    "$HOME"/workspace/tests/rudy/RU-03/*) ;;
    *) echo "請指定 RU-03 隔離目錄" >&2; exit 1 ;;
esac
repo=$(cd "${1:?請指定 Corgi 儲存庫}" && pwd -P)
version=v0.0.0-20261222222637-7d288704fddd
rev=7d288704fdddcce726ccd9de247c3da67da5f199
[[ $(git -C "$repo" rev-parse "$rev:sdks/go") == 51c592dae3144abf7e0edc851831dfa240321d9e ]]
probe=$(mktemp -d "$RUDY_TEST_ROOT/source.XXXXXXXX")
module=$(git -C "$repo" show "$rev:sdks/go/go.mod" | awk '$1 == "module" {print $2}')
origin=${module%/sdks/go}
sed "s#github.com/kywk/corgi/sdks/go#$module#g" "$(dirname "$0")/testdata/replay_test.go" > "$probe/replay_test.go"
cd "$probe"
export GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_NOSYSTEM=1 GIT_ALLOW_PROTOCOL=file
export GIT_CONFIG_COUNT=1 GIT_CONFIG_KEY_0="url.file://$repo.insteadOf"
export GIT_CONFIG_VALUE_0=https://$origin
export GOPRIVATE=$origin GOPROXY=direct
cat > go.mod <<MOD
module example.invalid/consumer

go 1.26.0

require $module $version
MOD
cat > go.sum <<SUM
$module $version h1:bnpE9KYXj2hG6dvCnx6nj/5/+VyMGzWsr4Wj40awEZk=
$module $version/go.mod h1:RC6LxQdshiQd7HJt12PTHHBaI70bHoDIjKQenkx5c2s=
SUM
go version
go mod download "$module"
go mod verify
GOPROXY=off go test -mod=readonly -v -count=1 .
