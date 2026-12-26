# Rudy

Rudy 是供消費端專案共用的 Go 函式庫，讓各專案用一致的方式呼叫模型或委派任務給 Agent。消費端決定每次使用哪個來源，Rudy 負責執行呼叫。

**目前可直連模型與外部 A2A 1.0 Agent，並可透過 Corgi 委派任務。** [`model`](model/client.go) 套件支援 Chat Completions 與 Responses 的一般請求、串流、工具呼叫格式及連線檢查，用法見[串流與工具範例](examples/model/conversation.go)。[`agent`](agent/client.go) 套件支援名片核對、送件、查件、等待、取消與事件串流，用法見[任務保存與接續範例](examples/agent/task.go)。[`corgi`](corgi/client.go) 套件支援子專案、探索、受管任務、回條驗證與停止查證，用法見[子專案範例](examples/corgi/provision.go)與[受管任務範例](examples/corgi/task.go)。[`runner`](runner/runner.go) 套件以同一個 `Run` 呼叫三種來源，並驗證成果結構與回條政策，用法見[切換來源範例](examples/runner/report.go)。[共用契約範例](examples/contract/consumer.go)示範如何注入 `Runner` 和判斷未知受理。[`observe`](observe/observe.go) 提供選用的 slog 與 OpenTelemetry 觀測，[`rudytest`](rudytest/server.go) 供消費端在測試中模擬三種來源，用法見[測試範例](examples/rudytest/consumer_test.go)。最新穩定版為 `v0.2.0`。[`v1.0.0-rc.1`](CHANGELOG.md) 為已發布的候選版，沿用 `v0.2.0` 的公開介面與保存格式。請先核對[相容範圍](docs/release.md#相容範圍)。

正式使用請安裝 `v0.2.0`。驗收候選版時，將版號改為 `v1.0.0-rc.1`。

```sh
go get github.com/kywk/rudy@v0.2.0
```

業務程式只需準備來源與請求，換來源時不必改寫呼叫方式：

```go
source := rudy.Source{
    ID: "summary", Version: "1", Kind: rudy.SourceModel,
    Endpoint: "https://model.example.com/v1", Protocol: rudy.Responses,
    Model: "sample", CredentialRef: "MODEL_API_KEY",
    Runtime: rudy.Runtime{Credentials: rudy.EnvResolver{}},
}
result, err := runner.Runner{}.Run(ctx, source, rudy.Request{
    RequestID: "request-1", MessageID: "message-1", // 送件前固定並保存。
    Input: rudy.Input{Text: "請摘要這份報告"},
}, rudy.RunOptions{})
```

使用前請先讀[消費端呼叫契約](docs/consumer-contract.md)，其他主題見[文件導覽](docs/README.md)。參與開發者從 [PM 交接](docs/tracking/handoff/start.md)開始。

## 支援範圍

| 呼叫方式 | 支援範圍 | 執行時需要 Corgi 嗎？ |
| --- | --- | --- |
| 直連模型 | 透過 LLM Gateway 或 OpenAI 相容端點使用 Chat Completions、Responses API | 否 |
| 直連 Agent | A2A 1.0，支援 HTTP+JSON 與 JSON-RPC | 否 |
| 透過 Corgi 委派 | 透過 Corgi 官方 Go SDK 呼叫已發布的 Agent | 是 |

目前只提供 Go 函式庫。MCP 用戶端與伺服器、Bridge 主動連線與領件、本機 CLI Agent 留待後續評估。Agent 工作流程編排由消費端負責。

## 呼叫與管理

當不同來源能接受相同的業務輸入與輸出契約時，消費端可透過 `Run` 呼叫選定的來源並等待最終結果。若 Agent 回傳任務編號，消費端可在等待前透過回呼保存紀錄。需要自行控制送件與查件時，可使用 Agent 專用介面。

詳見[消費端呼叫契約](docs/consumer-contract.md)，涵蓋共用輸入與輸出、JSON Schema 驗證、串流、來源管理及任務查回。中斷等待不會自動取消遠端工作，送件結果不明時也不自動重送或改派。

使用 Corgi 時，可指定既有專案，或由消費端明確要求為工作區建立子專案。詳見 [Corgi 整合契約](docs/corgi-integration.md)。Rudy 分開回報任務執行狀態與結果驗證狀態。即使回條驗證失敗，已完成的任務仍保留完成紀錄。

## 連線、容錯與監控

內網與本機端點須明確核准。Rudy 預設只對指定的唯讀操作做有限重試，不自動重送推論或 Agent 任務。監控可選用，預設診斷資料排除憑證與請求、回應內容。各項逾時、錯誤分類與觀測方式見[連線與執行規則](docs/operations.md)。

## 發布與升級

Rudy 使用單一 Go Module `github.com/kywk/rudy`，最低版本為 Go 1.26.0，建議使用 Go 1.26.12。各消費端固定使用的版本，自行安排升級與部署。

套件分工、版本政策、離線建置與共用測試方式見[模組設計、發布與升級](docs/release.md)。

`v0.1.0` 以 Bloodhound 首次導入和隔離環境的真實 Corgi Gateway 完成驗收。`v0.x` 可能調整公開介面，升級前請先看[變更紀錄](CHANGELOG.md)。`v1` 預定承諾的內容見[相容範圍](docs/release.md#相容範圍)。發布、升級協助與故障排除見[維護手冊](docs/maintenance.md)。`v1.0.0` 定版前的待辦見 [PM 交接](docs/tracking/handoff/start.md#待使用者決定)。

## 設計決策

- [領域詞彙](GLOSSARY.md)
- [0001　消費端各自引入與升級 Rudy](docs/adr/0001-embedded-go-library.md)
- [0002　消費端決定來源與備援](docs/adr/0002-consumer-routing.md)
- [0003　透過 Corgi 官方 SDK 整合](docs/adr/0003-corgi-sdk.md)
- [0004　保留統一呼叫與專用介面](docs/adr/0004-invocation-interfaces.md)
- [0005　消費端保存任務紀錄並決定是否重派](docs/adr/0005-task-recovery.md)
- [0006　分開處理中斷等待、任務取消與停止查證](docs/adr/0006-cancellation-and-stop.md)
- [0007　分開回報執行狀態與結果驗證](docs/adr/0007-execution-and-verification.md)
- [0008　以單一 Go Module 發布各管道](docs/adr/0008-single-go-module.md)
- [0009　逐管道驗收並移除重複的通訊實作](docs/adr/0009-consumer-cutover.md)

## 授權

Copyright 2026 yu-zhi.chen。以 [Apache License 2.0](LICENSE) 授權，散布時請保留 [NOTICE](NOTICE)。
