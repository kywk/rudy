#!/usr/bin/env bash
# 以指定提交產生正式模組，由沒有相鄰原始碼的外部消費端下載、執行範例並離線建置。
# bash scripts/isolated.sh RU-19 <批號> bash tests/candidate/check.sh <完整提交> <模組代理>
# 相依模組取自第二個引數，例如 file://<已下載的 GOMODCACHE>/cache/download 或 https://proxy.golang.org。
set -euo pipefail
root=$(cd "${RUDY_TEST_ROOT:?請透過 scripts/isolated.sh 執行}" && pwd -P)
if [[ $# != 2 || ! $1 =~ ^[0-9a-f]{40}$ ]]; then
    echo "請提供 40 位完整提交雜湊及模組代理" >&2
    exit 2
fi
rev=$1
rudy=$(cd "$(dirname "$0")/../.." && pwd -P)
module=github.com/kywk/rudy
work=$(mktemp -d "$root/candidate.XXXXXXXX")
fail() { echo "未通過：$*" >&2; exit 1; }

# 只在本程序把正式網址導向本機複本，等同提交公開後的下載。相依模組不受影響。
git clone -q --bare "$rudy" "$work/rudy.git"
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
go get "$module@$rev"
go mod tidy
go vet ./...
go test -count=1 ./...
go mod verify

# 版本與校驗：沒有替換，相依版本與 Rudy 宣告一致，校驗值不衝突。
version=$(go list -m -f '{{.Version}}' "$module")
[[ $version == *"${rev:0:12}" ]] || fail "取得的 Rudy 是 $version"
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
