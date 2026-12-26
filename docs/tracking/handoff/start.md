# Rudy 開發 PM 交接

**[v1.0.0-rc.1 驗收](../v1/rc1.md)的唯一候選提交為 `746cba8b0cd598c185b55aaca5a70071a7ea7ba4`。** 已於 2026-12-25 發布，標籤不可移動。四個消費端仍使用 [v0.2.0](../v1/v0.2.0.md)，正在準備 SIT。正式版 `v1.0.0` 尚未發布。[RU-27 審查](../v1/review.md)記錄當時的缺口，最新處置見 [RU-29](../v1/rc1.md)。

## 一句啟動指令

```text
請接任 Rudy 開發 PM，先讀 AGENTS.md、docs/tracking/handoff/start.md 與 docs/tracking/v1/rc1.md，沿用 Q1～Q48 和 Go 1.26，彙整四個消費端的 SIT 結果，確認是否需要修正或另立候選版，再準備 v1.0.0 定版。收到使用者明確核准前不推送、標記或發布 Rudy。
```

## 待使用者決定

- Corgi Go SDK 先維持 v0.1.x，是否發布 SDK v1 另案決定。
- SIT 通過後，是否以 RC 內容發布正式版 `v1.0.0`，以及四案何時升級。Bloodhound 升級時須先讓 `tests/rudy/check.sh` 接受新版號。
- 四個消費端何時部署。

## 消費端版本

2026-12-26 核對遠端 `main`，均使用 `v0.2.0`，尚未部署。RC 只在隔離副本驗證。

| 消費端 | 基準分支 | 提交 | 未驗項目 |
| --- | --- | --- | --- |
| Bloodhound | `main` | `321a1ac` | 真實模型與真實 Agent。正式升級前須讓靜態腳本接受 RC 版號 |
| Charlotte | `main` | `406d24d` | 真實服務。含新的客服畫面，RC 回歸使用較早的 `67226fc` |
| Whippet | `main` | `3431a44` | 映像建置、Worker adapter、MCP 選測 |
| Airedale | `main` | `22cb395` | 產品對真實 Gateway 的 RC 驗收、實站版號與在途任務。原先失敗的 3 項選配資料庫測試已修正並通過 |

Airedale 的 Corgi 派工只保留 Rudy 一條路徑，legacy 開關與舊紀錄格式已於 2026-12-26 移除。Whippet、Airedale 與 Corgi 於 2026-12-26 移除沒有呼叫點的程式，各庫只留 `main`，Corgi 的 GitHub 預設分支已改為 `main`。Charlotte 在 `67226fc` 已補上直連 Agent 完成卻沒有成果時查原任務一次。收到 HTTP 503 不再查，撤權後不查。Charlotte 的模型、附件辨識、外部 Agent 與 Corgi 呼叫使用 Rudy，embeddings 與 OCR 維持自有程式。

## 接手基準

- P0～P6 已合回 `main`，並推送到公開儲存庫 `github.com/kywk/rudy`。之後的推送仍須另行授權。提交與結果見 [P3](../p3.md)、[RU-14](../p4.md)、[RU-15](../p4-tasks.md)、[RU-16](../p5-run.md)、[RU-17、RU-18](../p5.md)、[RU-19](../p5-candidate.md)、[P6](../p6.md) 紀錄。早期批次已結案，本次保留狀態見 [RU-29](../v1/rc1.md#未驗與清理)。先核對當下的路徑、分支、HEAD、工作樹與未提交修改，保留其他人的變更。
- 依[專案規範](../../../AGENTS.md)讀[產品規格](../../requirements/spec.md)、[架構](../../architecture/overview.md)與[任務卡](../tasks.md)。沿用 [Q1～Q48](../../requirements/decisions.md)，Q36 的最低版本為 Go 1.26.0。
- 三種管道與統一的 [`runner`](../../../runner/runner.go) 均可完整呼叫。已發布 `v0.1.0`（`aa26e2a`）與 [`v0.1.1`](../p7.md#v011-補強)（`23e47e4`）、[`v0.1.2`](../p7.md#v012-補強)（`7db7774`），標籤不可移動。最新版為 [`v0.2.0`](../v1/v0.2.0.md)（`0844f25`），校驗值見[維護手冊](../../maintenance.md#已發布版本)。消費端現況見[消費端版本](#消費端版本)，已裁定的需求見 [P6](../p6.md#whippet-回報的需求)與 [P7](../p7.md#v011-補強)。
- 真實 Gateway 的驗收以 [tests/gateway](../../../tests/gateway/README.md) 重現。
- Corgi SDK 使用[正式模組路徑](../corgi-rc1.md#正式模組路徑) `github.com/kywk/corgi/sdks/go` v0.1.0，可直接下載，不必映射來源。RC 驗收使用 Corgi `03829057`，SDK 與 v0.1.0 僅差 README。候選提交後，Corgi `main` 與 `origin/main` 已納入 `641af03c` 的相容承諾與測試，執行程式相同。
- `go mod download all` 會在 `go.sum` 寫入多餘校驗值，之後要執行 `go mod tidy`。
- 不要同時重複執行多份 `tests/corgi`，否則會[耗盡臨時埠](../p4-tasks.md#結果)而出現連線失敗。
- [P2](../p2.md#未驗與限制)、[P3](../p3.md#未驗與限制)、[RU-14](../p4.md#未驗與限制)、[RU-15](../p4-tasks.md#未驗與限制)、[RU-16](../p5-run.md#未驗與限制) 與 [P5](../p5.md#未驗與限制) 的未驗項目不阻擋上述工作。真實模型與真實 Agent 屬選驗，須另行授權。

## 派工與收尾

1. **開工**　從已核對的原分支建立本批功能分支。依[追蹤規範](../../../.agent-rules/tracking.md)登記負責人、可寫路徑、工作樹與驗收案例後標為 `active`。根套件、相依檔、任務表及整合分支由 PM 統一維護。先提交公開介面樁與行為約定，實作與黑箱驗收即可同時開工。
2. **派工**　依 `herdr-workflow`、`herdr-core` 核對 Rudy 父終端和審批模式，使用 `hc run --bg --parent`，確認左側欄巢狀顯示。子代理只收到任務卡、必要介面、寫入邊界、隔離路徑及驗收條件。使用者於 2026-12-23 指示暫不使用 GPT 模型，實作採 Claude Opus 5.6，獨立驗收採 Claude Sonnet 5.6。驗收後關閉並移除本批子對話。
3. **驗證**　工作樹放在 `~/workspace/worktrees/rudy/`，測試在該工作樹透過 `bash scripts/isolated.sh <卡號> <新批號> <命令>` 執行，並將 Go 1.26.12 的 bin 放在 PATH 最前方。每卡只驗必要行為，合流時刪除重複測試、補足缺口。依[驗收矩陣](../../requirements/acceptance.md)記錄實際版本、請求次數與未驗風險。
4. **合流**　每波合回功能分支後做必要整合檢查。全部完成後依[驗證規範](../../../.agent-rules/verification.md)以 Go 1.26 系列與主要開發版建置、測試並檢查競態、相依及文件。更新任務卡與交接，再合回原分支並清理本批資源。提交前載入 `smart-commit`。未另行授權不推送、發布、部署、使用真實資料或呼叫付費服務。
