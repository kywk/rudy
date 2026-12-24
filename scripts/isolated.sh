#!/usr/bin/env bash
# 在工作樹執行命令。每張卡、每個批號有獨立的 Go 快取及暫存位置。
set -euo pipefail
if [[ $# -lt 3 || ! $1 =~ ^[A-Za-z0-9_-]+$ || ! $2 =~ ^[A-Za-z0-9_-]+$ ]]; then
    echo "用法：bash scripts/isolated.sh 卡號 批號 命令 [引數…]" >&2
    exit 2
fi
workspace="$HOME/workspace"
case "$(pwd -P)/" in
    "$workspace"/worktrees/*|"$workspace"/tests/*) ;;
    *) echo "請在 ~/workspace/worktrees 或 ~/workspace/tests 的隔離副本執行" >&2; exit 1 ;;
esac
# 逐層檢查，避免透過既有連結在同步目錄建立檔案。
prepare_dir() {
    if [[ -L $1 ]]; then
        echo "隔離路徑不可為符號連結：$1" >&2
        exit 1
    fi
    mkdir -p "$1" # 同一批號可同時執行多個命令。
}
base="$workspace"
for part in tests rudy "$1" "$2"; do
    base="$base/$part"
    prepare_dir "$base"
done
shift 2
for part in tmp cache mod path; do
    prepare_dir "$base/$part"
done
unset GOROOT
export RUDY_TEST_ROOT="$base" TMPDIR="$base/tmp" GOTMPDIR="$base/tmp"
export GOCACHE="$base/cache" GOMODCACHE="$base/mod" GOPATH="$base/path"
export GOTOOLCHAIN=local GOWORK=off GOENV=off GOFLAGS=""
exec "$@"
