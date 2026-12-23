#!/usr/bin/env bash
# 使用 scripts/isolated.sh 啟動。兩套候選只在隔離副本解析，不加入 Rudy 依賴。
set -euo pipefail
: "${RUDY_TEST_ROOT:?請先透過 scripts/isolated.sh 啟動}"
[[ $GOTOOLCHAIN == local && $GOWORK == off && $RUDY_TEST_ROOT == "$HOME"/workspace/tests/rudy/* ]]
low=${1:?指定最低版本 go 執行檔}
main=${2:?指定主要版本 go 執行檔}
"$low" version
"$main" version
src=$(cd "$(dirname "$0")"/testdata && pwd -P)
dir=$(mktemp -d "$RUDY_TEST_ROOT/probes.XXXXXXXX")
cd "$dir"
for suite in core a2a; do
    mkdir "$suite"
    cp "$src/$suite.mod" "$suite/go.mod"
    cp "$src/$suite.sum" "$suite/go.sum"
    cp "$src/transport_test.go" "$src/${suite}_test.go" "$suite/"
done

# 確認確實因最低 Go 版本被拒。網路或校驗失敗不算通過。
for dep in github.com/a2aproject/a2a-go/v2@v2.9.0 github.com/openai/openai-go/v3@v3.111.0 go.opentelemetry.io/otel/trace@v1.48.0; do
    if msg=$("$low" mod download "$dep" 2>&1); then
        echo "意外接受 $dep" >&2
        exit 1
    fi
    printf '%s\n' "$msg"
    [[ "$msg" == *"$dep requires go >= 1.26.0"* ]]
done
(cd core && "$low" test -mod=readonly -v ./...)
(cd core && "$main" test -mod=readonly -v ./...)
(cd a2a && "$main" test -mod=readonly -v ./...)
