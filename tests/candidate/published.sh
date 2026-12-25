#!/usr/bin/env bash
# 發布後以全新快取從公開來源下載指定版本，核對提交與校驗值，再由外部消費端建置並執行範例測試。
# bash scripts/isolated.sh <卡號> <新批號> bash tests/candidate/published.sh <版本標籤> <完整提交> <h1 校驗值>
# 校驗值取自標記前的封裝預演（check.sh）。
set -euo pipefail
root=$(cd "${RUDY_TEST_ROOT:?請透過 scripts/isolated.sh 執行}" && pwd -P)
if [[ $# -ne 3 || ! $1 =~ ^v[0-9]+\.[0-9]+\.[0-9]+(-rc\.[1-9][0-9]*)?$ || ! $2 =~ ^[0-9a-f]{40}$ || $3 != h1:* ]]; then
    echo "請提供版本標籤、40 位完整提交雜湊與 h1: 開頭的校驗值" >&2
    exit 2
fi
tag=$1 rev=$2 want=$3
module=github.com/kywk/rudy
fail() { echo "未通過：$*" >&2; exit 1; }

# 每次使用新的模組快取，避免讀到封裝預演留下的同版號內容。
work=$(mktemp -d "$root/published.XXXXXXXX")
export GOMODCACHE="$work/mod" GOFLAGS=-modcacherw GOTELEMETRYDIR="$work/telemetry"
export GOPROXY=https://proxy.golang.org GOSUMDB=sum.golang.org GOPRIVATE="" GONOPROXY="" GONOSUMDB=""
go version

mkdir "$work/consumer"
cd "$work/consumer"
printf 'module example.invalid/consumer\n\ngo 1.26.0\n' > go.mod
go mod download "$module@$tag" || fail "公開來源還沒有 $tag"
info="$GOMODCACHE/cache/download/$module/@v/$tag"
grep -q "\"$rev\"" "$info.info" || fail "$tag 不是來自 $rev"
got=$(cat "$info.ziphash")
[[ $got == "$want" ]] || fail "校驗值是 $got"

cp -R "$GOMODCACHE/$module@$tag/examples/." .
find . -name '*.go' -exec sed -i.bak "s#\"$module/examples/#\"example.invalid/consumer/#" {} +
find . -name '*.bak' -delete
go get "$module@$tag"
go mod tidy
go build ./...
go test -count=1 ./...
go mod verify
[[ $(go list -m -f '{{.Version}}{{with .Replace}} 替換{{end}}' "$module") == "$tag" ]] || fail "實際採用的不是 $tag"
echo "$tag $got"
echo "公開下載檢查通過"
