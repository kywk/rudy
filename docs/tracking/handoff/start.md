# Rudy 開發 PM 交接

**下一張是 RU-16，可直接開工。** P0～P4、RU-17 與 RU-18 已完成。2026-12-24 的[任務卡](../tasks.md)共 17 張完成、1 張可開工、9 張待前置。

## 一句啟動指令

```text
請接任 Rudy 開發 PM，先讀 AGENTS.md 與 docs/tracking/handoff/start.md，沿用 Q1～Q48 和 Go 1.26，從 RU-16 開始派工，依交接規則透過 Herdr 派工、平行開發與獨立驗收，完成後合回原分支、清理環境並更新交接。子代理使用 Claude Opus 5.6 與 Sonnet 5.6。
```

## 接手基準

- P3、P4、RU-17 與 RU-18 已合回本機 `main`，未推送。提交與結果見 [P3](../p3.md)、[RU-14](../p4.md)、[RU-15](../p4-tasks.md)、[P5](../p5.md) 紀錄。Rudy 的工作樹、暫存分支、測試產物與子代理對話均已清理。先核對當下的路徑、分支、HEAD、工作樹與未提交修改，保留其他人的變更。
- 依[專案規範](../../../AGENTS.md)讀[產品規格](../../requirements/spec.md)、[架構](../../architecture/overview.md)與[任務卡](../tasks.md)。沿用 [Q1～Q48](../../requirements/decisions.md)，Q36 的最低版本為 Go 1.26.0。
- [`model`](../../../model/client.go)、[`agent`](../../../agent/client.go) 與 [`corgi`](../../../corgi/task.go) 均可完整呼叫。RU-16 組裝統一 `Run` 與結構驗證，填入目前保持 `unverified` 的 `Verification.Schema`。
- Corgi 的 `Send`、`Stream` 已在送件前執行 `Resolve`，並自行驗證回條，RU-16 不必重做。統一輸入若含 `Metadata`，Corgi 會在送件前拒絕。
- Corgi SDK 固定為遠端 `main` 的 [`fef9d837`](../corgi-rc1.md)。Corgi 本機工作樹仍在 `b85909cf`，未代為更新。
- 新的隔離批號須先依 [P4 紀錄](../p4.md#結果)映射 Corgi SDK 來源。`go mod download all` 會在 `go.sum` 寫入多餘校驗值，之後要執行 `go mod tidy`。
- 不要同時重複執行多份 `tests/corgi`，否則會[耗盡臨時埠](../p4-tasks.md#結果)而出現連線失敗。

## 待決

**須在 RU-19 前決定** Corgi SDK 的正式取得方式。Rudy 的 `go.mod` 已引用 `github.com/whippet/corgi/sdks/go`，實際儲存庫在 `github.com/kywk/corgi`。引用 Rudy 的消費端即使不用 Corgi，也可能需要來源映射或模組代理。

- [P2](../p2.md#未驗與限制)、[P3](../p3.md#未驗與限制)、[RU-14](../p4.md#未驗與限制)、[RU-15](../p4-tasks.md#未驗與限制) 與 [P5](../p5.md#未驗與限制) 的未驗項目不阻擋上述工作。真實模型與真實 Agent 屬選驗，須另行授權。

## 派工與收尾

1. **開工**　從已核對的原分支建立本批功能分支。依[追蹤規範](../../../.agent-rules/tracking.md)登記負責人、可寫路徑、工作樹與驗收案例後標為 `active`。根套件、相依檔、任務表及整合分支由 PM 統一維護。先提交公開介面樁與行為約定，實作與黑箱驗收即可同時開工。
2. **派工**　依 `herdr-workflow`、`herdr-core` 核對 Rudy 父終端和審批模式，使用 `hc run --bg --parent`，確認左側欄巢狀顯示。子代理只收到任務卡、必要介面、寫入邊界、隔離路徑及驗收條件。使用者於 2026-12-23 指示暫不使用 GPT 模型，實作採 Claude Opus 5.6，獨立驗收採 Claude Sonnet 5.6。驗收後關閉並移除本批子對話。
3. **驗證**　工作樹放在 `~/workspace/worktrees/rudy/`，測試在該工作樹透過 `bash scripts/isolated.sh <卡號> <新批號> <命令>` 執行，並將 Go 1.26.12 的 bin 放在 PATH 最前方。每卡只驗必要行為，合流時刪除重複測試、補足缺口。依[驗收矩陣](../../requirements/acceptance.md)記錄實際版本、請求次數與未驗風險。
4. **合流**　每波合回功能分支後做必要整合檢查。全部完成後依[驗證規範](../../../.agent-rules/verification.md)以 Go 1.26 系列與主要開發版建置、測試並檢查競態、相依及文件。更新任務卡與交接，再合回原分支並清理本批資源。提交前載入 `smart-commit`。未另行授權不推送、發布、部署、使用真實資料或呼叫付費服務。
