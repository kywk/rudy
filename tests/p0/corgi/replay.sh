#!/usr/bin/env bash
# 在 Rudy 隔離工作樹內由 scripts/isolated.sh 啟動，僅複製指定提交。
set -euo pipefail
case "$(cd "${RUDY_TEST_ROOT:?請透過 scripts/isolated.sh 執行}" && pwd -P)" in
    "$HOME"/workspace/tests/rudy/RU-03/*) ;;
    *) echo "請指定 RU-03 隔離目錄" >&2; exit 1 ;;
esac
source_repo="${1:?請提供 Corgi 儲存庫路徑}"
commit=7d288704fdddcce726ccd9de247c3da67da5f199
probe="$(cd "$(dirname "$0")/testdata" && pwd -P)"
dest="$(mktemp -d "$RUDY_TEST_ROOT/corgi.XXXXXXXX")"
go_dir="$HOME/.local/share/mise/installs/go"
gateway_go="${GATEWAY_GO:-$go_dir/1.27.4/bin/go}"
sdk_go="${SDK_GO:-$go_dir/1.23.12/bin/go}"

git -C "$source_repo" archive "$commit" sdks/go contracts internal go.mod go.sum | tar -xf - -C "$dest"
cd "$dest"
cp "$probe/control_test.go" internal/controlplane/rudy_test.go
cp "$probe/dataplane_test.go" internal/dataplane/a2a/rudy_test.go
cp "$probe/sdk_test.go" sdks/go/rudy_test.go
"$gateway_go" version
"$gateway_go" test -mod=readonly -v ./internal/controlplane ./internal/dataplane/a2a \
    -run '^Test(Rudy.*|Discovery|JWKS|Provision|ListAndCancel|NegotiatedEvidence|Recovery.*|Seam3KeyRingAuthUsageAndMultimodal)$'
cd sdks/go
"$sdk_go" version
"$sdk_go" test -mod=readonly -v ./...
