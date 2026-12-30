# Rudy 文件導覽

## 使用與維護

| 需求 | 說明與範例 |
| --- | --- |
| 第一次呼叫 | [AI 對話網站](chat-example.md) · [注入 Runner](../examples/contract/consumer.go) · [切換來源](../examples/runner/report.go) |
| 模型與 Agent | [呼叫契約](consumer-contract.md) · [模型串流](../examples/model/conversation.go) · [任務接續](../examples/agent/task.go) |
| Corgi | [整合契約](corgi-integration.md) · [建立子專案](../examples/corgi/provision.go) · [受管任務](../examples/corgi/task.go) |
| 連線與觀測 | [執行規則](operations.md) · [觀測範例](../examples/observe/observe.go) · [模擬服務](../examples/rudytest/consumer_test.go) |
| 發布與升級 | [變更紀錄](../CHANGELOG.md) · [相容範圍](release.md#相容範圍) · [維護手冊](maintenance.md) |

## 設計與驗收

[產品規格](requirements/spec.md)定義預期行為，[架構](architecture/overview.md)說明套件邊界，[設計](architecture/design.md)定義各管道的精確規則，[驗收矩陣](requirements/acceptance.md)列出通過條件。精確的 Go 簽章與保存格式見[公開介面清單](../tests/api/api.txt)和[格式樣本](../tests/api/testdata)。

開發時參考[專案規範](../AGENTS.md)。查詢進度與歷次驗收請看[交接](tracking/handoff/start.md)、[任務卡](tracking/tasks.md)與[分批計畫](tracking/implementation-plan.md)。

## 設計決策

[Q1～Q48](requirements/decisions.md)對照需求、契約與驗收案例。

- [領域詞彙](../GLOSSARY.md)
- [0001　消費端各自引入與升級 Rudy](adr/0001-embedded-go-library.md)
- [0002　消費端決定來源與備援](adr/0002-consumer-routing.md)
- [0003　透過 Corgi 官方 SDK 整合](adr/0003-corgi-sdk.md)
- [0004　保留統一呼叫與專用介面](adr/0004-invocation-interfaces.md)
- [0005　消費端保存任務紀錄並決定是否重派](adr/0005-task-recovery.md)
- [0006　分開處理中斷等待、任務取消與停止查證](adr/0006-cancellation-and-stop.md)
- [0007　分開回報執行狀態與結果驗證](adr/0007-execution-and-verification.md)
- [0008　以單一 Go Module 發布各管道](adr/0008-single-go-module.md)
- [0009　逐管道驗收並移除重複的通訊實作](adr/0009-consumer-cutover.md)
