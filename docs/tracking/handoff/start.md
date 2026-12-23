# Rudy 開發 PM 交接

**下一批可並行 RU-17 觀測與 RU-18 測試工具。P4 受管 Agent 等待 Corgi 修正合回並推送。** P0～P3 已完成。2026-12-23 的[任務卡](../tasks.md)共 12 張完成、2 張可開工、1 張受阻、12 張待前置。

## 一句啟動指令

```text
請接任 Rudy 開發 PM，先讀 AGENTS.md 與 docs/tracking/handoff/start.md，沿用 Q1～Q48 和 Go 1.26，並行 RU-17 與 RU-18，依交接規則透過 Herdr 派工、平行開發與獨立驗收，完成後合回原分支、清理環境並更新交接。子代理使用 Claude Opus 5.6 與 Sonnet 5.6。
```

Corgi 修正已合回並推送時，改從 RU-13 固定版本開始，接著開 RU-14。

## 接手基準

- P3 已合回本機 `main`，提交與結果見 [P3 紀錄](../p3.md)。Rudy 的工作樹、暫存分支、測試產物與子代理對話均已清理。先核對當下的路徑、分支、HEAD、工作樹與未提交修改，保留其他人的變更。
- 依[專案規範](../../../AGENTS.md)讀[產品規格](../../requirements/spec.md)、[架構](../../architecture/overview.md)與[任務卡](../tasks.md)。沿用 [Q1～Q48](../../requirements/decisions.md)，Q36 的最低版本為 Go 1.26.0。
- 可重用 `internal/transport`、`internal/retry` 與 [P1 使用方式](../../operations.md#管道如何套用期限)。[`model`](../../../model/client.go) 與 [`agent`](../../../agent/client.go) 是目前的兩個管道，統一執行器屬 RU-16。

## 可開工與阻塞

| 工作 | 起點 |
| --- | --- |
| [RU-17](../tasks.md#ru-17-用量與觀測) 用量與觀測 | `model` 與 `agent` 都尚未呼叫 `Runtime.Observer` |
| [RU-18](../tasks.md#ru-18-共用測試工具與故障案例) 測試工具 | 參考 [tests/model](../../../tests/model) 與 [tests/agent](../../../tests/agent) 的模擬端點 |
| **RU-13 受阻** | 三項修正在 Corgi 本機分支 `fix/sdk-evidence`（`b70e4a97`，工作樹 `~/workspace/worktrees/corgi/sdk-evidence`），已驗收、未推送。由使用者決定合回與推送，之後依 [RC1 對照](../corgi-rc1.md#解除-ru-13-的剩餘條件)固定版本。該工作樹與分支須保留 |

- [P2](../p2.md#未驗與限制) 與 [P3](../p3.md#未驗與限制) 的未驗項目不阻擋上述工作。真實模型與真實 Agent 屬選驗，須另行授權。

## 派工與收尾

1. **開工**　從已核對的原分支建立本批功能分支。依[追蹤規範](../../../.agent-rules/tracking.md)登記負責人、可寫路徑、工作樹與驗收案例後標為 `active`。根套件、相依檔、任務表及整合分支由 PM 統一維護。先提交公開介面樁與行為約定，實作與黑箱驗收即可同時開工。
2. **派工**　依 `herdr-workflow`、`herdr-core` 核對 Rudy 父終端和審批模式，使用 `hc run --bg --parent`，確認左側欄巢狀顯示。子代理只收到任務卡、必要介面、寫入邊界、隔離路徑及驗收條件。使用者於 2026-12-23 指示暫不使用 GPT 模型，實作採 Claude Opus 5.6，獨立驗收採 Claude Sonnet 5.6。驗收後關閉並移除本批子對話。
3. **驗證**　工作樹放在 `~/workspace/worktrees/rudy/`，測試在該工作樹透過 `bash scripts/isolated.sh <卡號> <新批號> <命令>` 執行，並將 Go 1.26.12 的 bin 放在 PATH 最前方。每卡只驗必要行為，合流時刪除重複測試、補足缺口。依[驗收矩陣](../../requirements/acceptance.md)記錄實際版本、請求次數與未驗風險。
4. **合流**　每波合回功能分支後做必要整合檢查。全部完成後依[驗證規範](../../../.agent-rules/verification.md)以 Go 1.26 系列與主要開發版建置、測試並檢查競態、相依及文件。更新任務卡與交接，再合回原分支並清理本批資源。提交前載入 `smart-commit`。未另行授權不推送、發布、部署、使用真實資料或呼叫付費服務。
