#!/usr/bin/env bash
# 在 Rudy 隔離工作樹根目錄透過 scripts/isolated.sh 執行。
set -euo pipefail
umask 077
: "${RUDY_TEST_ROOT:?請透過 scripts/isolated.sh 執行}"
case "$(cd "$RUDY_TEST_ROOT" && pwd -P)" in
    "$HOME"/workspace/tests/rudy/RU-04/*) ;;
    *) echo "請使用 RU-04 隔離目錄" >&2; exit 1 ;;
esac
revision=bf2bea4aa57f9c26f87d811285bca297b2f673c0
src=$(mktemp -d "$RUDY_TEST_ROOT/bloodhound.XXXXXXXX")
git -C "${1:?請指定 Bloodhound 儲存庫}" archive "$revision" | tar -xf - -C "$src"
cp tests/p0/bloodhound/testdata/rudy_test.go "$src/internal/site/"
cd "$src"
echo "Bloodhound $revision"
go version
go test -mod=readonly -count=1 -v -run '^Test(ChatAndProbe|AgentProbeAndImmediateReply|SaveBeforePollingAndResume|NoReplayOrLeak|Corgi.*|MultiFieldHTTPAndSAP|SiteAuthorizationAndRevocation|ConditionalReportAlwaysRechecksEvidence|OutboundA2AAndScopedMCP|DirectAndCorgi|RestartDoesNotResubmit|SettingsAllowlistAndAdminProbe|Rudy.*)$' ./internal/ai ./internal/site
