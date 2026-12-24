# 專案結構

[主規範](../AGENTS.md) · [架構總覽](../docs/architecture/overview.md)

以下為實作分工。尚未開工的目錄按需要建立。

| 範圍 | 寫入責任 |
| --- | --- |
| 根套件、`go.mod`、`go.sum`、公開型別 | 當批整合者。先確認介面，再讓各管道實作 |
| `model/`、`internal/openai/` | 模型請求、回應、工具呼叫格式及串流 |
| `agent/`、`internal/a2a/` | Agent 操作、兩種協定繫結、任務追蹤與串流 |
| `corgi/` | 透過官方 SDK 實作 Corgi 目標與任務操作 |
| `runner/` | 依來源種類組裝三種管道的統一執行與來源管理。管道套件不引用 |
| `internal/transport/`、`internal/retry/`、`internal/validation/`、`internal/telemetry/` | 各共用模組的負責人。底層模組不引入產品業務邏輯 |
| `observe/` | 選用的 slog 與 OpenTelemetry 觀測器。核心套件不引用 OpenTelemetry |
| `rudytest/` | 可由其他專案匯入的模擬服務與故障案例。正式套件不引用 |
| 套件旁的測試、共用測試套件、`tests/`、`examples/` | 各卡維護相應測試與範例。其他儲存庫需匯入的測試套件放在可公開匯入的位置 |
| `docs/`、`README.md`、`GLOSSARY.md` | 整合者彙整共用文件，任務負責人提交可核對的契約差異 |

Rudy 不放入消費端的 Prompt、角色路由、資料庫結構或憑證。各庫保有自己的程式、測試及提交紀錄。Corgi 通用修正放在 Corgi，Bloodhound 原案證據與權限驗證留在 Bloodhound。其他消費端只在各自導入時變更。
