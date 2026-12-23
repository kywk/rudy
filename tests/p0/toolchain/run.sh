#!/usr/bin/env bash
# 使用 scripts/isolated.sh 啟動。四項候選在同一份消費端模組內驗證。
set -euo pipefail
: "${RUDY_TEST_ROOT:?請先透過 scripts/isolated.sh 啟動}"
[[ $GOTOOLCHAIN == local && $GOWORK == off && $RUDY_TEST_ROOT == "$HOME"/workspace/tests/rudy/* ]]
low=${1:?指定最低版本 go 執行檔}
main=${2:?指定主要版本 go 執行檔}

check_go() {
    local actual
    actual=$("$1" env GOVERSION)
    if [[ $actual != "go$2."* ]]; then
        echo "預期 Go $2.x，實際為 $actual" >&2
        exit 1
    fi
    printf '%s\n' "$actual"
}
check_go "$low" 1.26
check_go "$main" 1.27

src=$(cd "$(dirname "$0")"/testdata && pwd -P)
dir=$(mktemp -d "$RUDY_TEST_ROOT/probes.XXXXXXXX")
cp "$src/consumer.mod" "$dir/go.mod"
cp "$src/consumer.sum" "$dir/go.sum"
cp "$src/"*_test.go "$dir/"
for tool in "$low" "$main"; do
    "$tool" -C "$dir" test -mod=readonly -v ./...
done
