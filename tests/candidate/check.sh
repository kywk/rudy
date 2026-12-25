#!/usr/bin/env bash
# 以指定提交產生正式模組，由沒有相鄰原始碼的外部消費端下載、執行範例並離線建置。
# bash scripts/isolated.sh RU-19 <批號> bash tests/candidate/check.sh <完整提交> <模組代理> [版本標籤]
# 相依模組取自第二個引數，例如 file://<已下載的 GOMODCACHE>/cache/download 或 https://proxy.golang.org。
# 提供版本標籤時，只在暫存的複本標記該提交，以正式版號預演，不更動來源儲存庫。
set -euo pipefail
root=$(cd "${RUDY_TEST_ROOT:?請透過 scripts/isolated.sh 執行}" && pwd -P)
tag=${3:-}
if [[ $# -lt 2 || $# -gt 3 || ! $1 =~ ^[0-9a-f]{40}$ || ! $tag =~ ^(v[0-9]+\.[0-9]+\.[0-9]+(-rc\.[1-9][0-9]*)?)?$ ]]; then
    echo "請提供 40 位完整提交雜湊、模組代理及選填的版本標籤" >&2
    exit 2
fi
rev=$1
rudy=$(cd "$(dirname "$0")/../.." && pwd -P)
module=github.com/kywk/rudy
work=$(mktemp -d "$root/candidate.XXXXXXXX")
fail() { echo "未通過：$*" >&2; exit 1; }

# 只在本程序把正式網址導向本機複本，等同提交公開後的下載。相依模組不受影響。
git clone -q --bare --no-tags "$rudy" "$work/rudy.git"
[[ -z $tag ]] || git -C "$work/rudy.git" -c tag.gpgSign=false tag "$tag" "$rev"
export GIT_CONFIG_COUNT=1 GIT_CONFIG_KEY_0="url.file://$work/rudy.git.insteadOf" GIT_CONFIG_VALUE_0="https://$module"
export GOPROXY=$2 GONOPROXY=$module GONOSUMDB=$module GOTELEMETRYDIR="$work/telemetry"
[[ $GOPROXY == file://* ]] && export GOSUMDB=off
go version

mkdir "$work/consumer"
git -C "$work/rudy.git" archive "$rev" examples | tar -xf - -C "$work/consumer" --strip-components 1
cd "$work/consumer"
find . -name '*.go' -exec sed -i.bak "s#\"$module/examples/#\"example.invalid/consumer/#" {} +
find . -name '*.bak' -delete
printf 'module example.invalid/consumer\n\ngo 1.26.0\n' > go.mod
go get "$module@${tag:-$rev}"
go mod tidy
go vet ./...
go test -count=1 ./...
go mod verify

# 版本與校驗：沒有替換，相依版本與 Rudy 宣告一致，校驗值不衝突。
version=$(go list -m -f '{{.Version}}' "$module")
if [[ -n $tag ]]; then [[ $version == "$tag" ]]; else [[ $version == *"${rev:0:12}" ]]; fi || fail "取得的 Rudy 是 $version"
# 重用批號時，快取可能留有同版號的舊內容。
info=$(go env GOMODCACHE)/cache/download/$module/@v/$version.info
grep -q "\"$rev\"" "$info" || fail "快取中的 $version 不是來自 $rev，請換批號"
git -C "$work/rudy.git" show "$rev:go.sum" > "$work/rudy.sum"
while read -r path ver sum; do
    want=$(awk -v p="$path" -v v="$ver" '$1==p && $2==v {print $3}' "$work/rudy.sum")
    [[ -z $want || $want == "$sum" ]] || fail "$path $ver 校驗值不同"
done < go.sum
direct=0
while read -r path ver; do
    direct=$((direct + 1))
    got=$(go list -m -f '{{.Version}}' "$path")
    [[ $got == "$ver" ]] || fail "$path 是 $got，Rudy 宣告 $ver"
done < <(git -C "$work/rudy.git" show "$rev:go.mod" | awk '/^require \(/{r=1;next} /^\)/{r=0} r && !/\/\/ indirect/{print $1, $2}')
((direct > 0)) || fail "讀不到 Rudy 的直接相依"

# 正式程式不載入模擬服務，只用單一管道時不連結其他管道的 SDK。
probe() {
    mkdir -p "only/$1"
    printf 'package main\n\nimport _ "%s/%s"\n\nfunc main() {}\n' "$module" "$1" > "only/$1/main.go"
    local deps
    deps=$(go list -deps "./only/$1")
    grep -qx "$module/$1" <<<"$deps" || fail "$1 未載入"
    if grep -qE "$2" <<<"$deps"; then fail "$1 載入了 $(grep -E "$2" <<<"$deps" | head -1)"; fi
}
probe model 'kywk/corgi|a2a-go|opentelemetry|rudytest|^testing$'
probe agent 'kywk/corgi|openai-go|opentelemetry|rudytest|^testing$'
probe corgi 'openai-go|opentelemetry|rudytest|^testing$'
probe runner 'opentelemetry|rudytest|^testing$'

# 離線：空的模組快取、停用代理與版本控制，只靠 vendor。
go mod vendor
grep -q "^# $module $version\$" vendor/modules.txt || fail "vendor 沒有 Rudy $version"
if grep '=>' vendor/modules.txt; then fail "存在 replace"; fi
if grep -rIlF "$HOME" --include='*.go' --include='*.mod' --include='modules.txt' . ; then fail "含開發機的絕對路徑"; fi
unset GIT_CONFIG_COUNT GIT_CONFIG_KEY_0 GIT_CONFIG_VALUE_0
mkdir "$work/empty"
export GOMODCACHE="$work/empty" GOPROXY=off GOVCS='*:off' GOFLAGS=-mod=vendor
go build ./...
go test -count=1 ./...
[[ -z $(find "$work/empty" -mindepth 1 -print -quit) ]] || fail "離線建置寫入了模組快取"

echo "版本 $version"
grep -E "^$module |^github.com/kywk/corgi/sdks/go " go.sum
echo "封裝檢查通過"
