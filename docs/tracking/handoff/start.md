# Rudy 開發 PM 交接

**下一批為 P3 外部 Agent，先開 RU-10，可並行 RU-17 與 RU-18。** P0、P1、P2 已完成。2026-12-23 的[任務卡](../tasks.md)共 9 張完成、3 張可開工、1 張受阻、14 張待前置。

## 一句啟動指令

```text
請接任 Rudy 開發 PM，先讀 AGENTS.md 與 docs/tracking/handoff/start.md，沿用 Q1～Q48 和 Go 1.26，從 RU-10 開始，依交接規則透過 Herdr 派工、平行開發與獨立驗收，完成 P3（RU-10～RU-12）後合回原分支、清理環境並更新交接。子代理使用 Claude Opus 5.6 與 Sonnet 5.6。
```

## 接手基準

- P2 已合回本機 `main`，提交與結果見 [P2 紀錄](../p2.md)。工作樹、暫存分支、測試產物與子代理對話均已清理。先核對當下的路徑、分支、HEAD、工作樹與未提交修改，保留其他人的變更。
- 依[專案規範](../../../AGENTS.md)讀[產品規格](../../requirements/spec.md)、[架構](../../architecture/overview.md)與[本批任務卡](../tasks.md#p3-外部-agent)。沿用 [Q1～Q48](../../requirements/decisions.md)，Q36 的最低版本為 Go 1.26.0。
- 可重用 `internal/transport`、`internal/retry` 與 [P1 使用方式](../../operations.md#管道如何套用期限)。[`model`](../../../model/client.go) 與 `internal/openai` 可作為管道分層、送件狀態判斷和串流期限的參考。統一執行器屬 RU-16。

## P3 依序交付

| 順序 | 負責範圍 | 獨立驗收重點 |
| --- | --- | --- |
| 1 · [RU-10](../tasks.md#ru-10-外部-a2a-與名片核對) | `internal/a2a/` 的協定用戶端與名片 | A03、A04、A09。兩種繫結都能區分立即訊息與任務，竄改名片或越界目的地不得擴權 |
| 2 · [RU-11](../tasks.md#ru-11-agent-任務生命週期) | `agent/` 的送件、查件、等待、恢復與取消 | A05、A10、A11。送件至多一次，先交付任務紀錄再等待，缺證不宣告停止 |
| 3 · [RU-12](../tasks.md#ru-12-agent-事件與中斷恢復) | `agent/` 事件介面、`internal/a2a/` 串流 | A10、A12。斷線沿用原任務，無額外送件 |

[RU-02 選型](../p0/toolchain.md)驗過 `github.com/a2aproject/a2a-go/v2` v2.9.0，須關閉預設傳輸，注入 Rudy 傳輸，並在 SDK 轉型前保留成果原件。相依由 PM 在實際匯入時加入。

## 平行工作與阻塞

- [RU-17](../tasks.md#ru-17-用量與觀測) 觀測與 [RU-18](../tasks.md#ru-18-共用測試工具與故障案例) 測試工具可並行，不列入 P3 完成條件。RU-18 可參考 [tests/model](../../../tests/model) 的模擬端點。`model` 尚未呼叫 `Runtime.Observer`，由 RU-17 接入。
- **RU-13 受阻，P3 可繼續。** Corgi 固定版 `7d288704` 接受未簽名名片的查回宣告、未提供 Retry-After，且建案斷線後送出兩次。P1 查核時 RC1 正修改同批檔案。接手前讀上游規範，確認整合提交與寫入責任，依[解除條件](../p1.md#ru-13-解除條件)用候選提交重播。完成三語 SDK、Gateway 與固定版本校驗後才開 RU-14。
- P2 的[未驗項目](../p2.md#未驗與限制)不阻擋 P3。真實模型屬選驗，須另行授權。

## 派工與收尾

1. **開工**　從已核對的原分支建立本批功能分支。依[追蹤規範](../../../.agent-rules/tracking.md)登記負責人、可寫路徑、工作樹與驗收案例後標為 `active`。根套件、相依檔、任務表及整合分支由 PM 統一維護。先提交公開介面樁與行為約定，實作與黑箱驗收即可同時開工。
2. **派工**　依 `herdr-workflow`、`herdr-core` 核對 Rudy 父終端和審批模式，使用 `hc run --bg --parent`，確認左側欄巢狀顯示。子代理只收到任務卡、必要介面、寫入邊界、隔離路徑及驗收條件。使用者於 2026-12-23 指示暫不使用 GPT 模型，實作採 Claude Opus 5.6，獨立驗收採 Claude Sonnet 5.6。驗收後關閉並移除本批子對話。
3. **驗證**　工作樹放在 `~/workspace/worktrees/rudy/`，測試在該工作樹透過 `bash scripts/isolated.sh <卡號> <新批號> <命令>` 執行，並將 Go 1.26.12 的 bin 放在 PATH 最前方。每卡只驗必要行為，合流時刪除重複測試、補足缺口。依[驗收矩陣](../../requirements/acceptance.md)記錄實際版本、請求次數與未驗風險。
4. **合流**　每波合回功能分支後做必要整合檢查。全部完成後依[驗證規範](../../../.agent-rules/verification.md)以 Go 1.26 系列與主要開發版建置、測試並檢查競態、相依及文件。更新任務卡與交接，再合回原分支並清理本批資源。提交前載入 `smart-commit`。未另行授權不推送、發布、部署、使用真實資料或呼叫付費服務。
