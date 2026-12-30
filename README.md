# Rudy

Rudy 是嵌入 Go 應用程式的函式庫。應用程式選定來源、授權並保存任務，Rudy 處理通訊與成果驗證。輸入與輸出契約相同時，換來源只需換設定。

## 安裝

需要 Go 1.26.0 以上。正式使用建議安裝 `v0.2.0`，`v1.0.0-rc.1` 供候選版驗收。升級前請看[變更紀錄](CHANGELOG.md)。

```sh
go get github.com/kywk/rudy@v0.2.0
```

## 使用方式

從 [AI 對話網站範例](docs/chat-example.md)開始，或用 [`runner.Runner{}.Run`](docs/consumer-contract.md#統一執行) 呼叫任一來源。只用直連管道時，無須部署 Corgi 或提供其金鑰。

| 管道 | 支援範圍 | Go 範例 |
| --- | --- | --- |
| 直連模型 | Chat Completions、Responses | [串流與工具](examples/model/conversation.go) |
| 直連 Agent | A2A 1.0 HTTP+JSON、JSON-RPC | [保存與接續任務](examples/agent/task.go) |
| Corgi 委派 | 透過官方 Go SDK 呼叫受管 Agent | [受管任務](examples/corgi/task.go) |

即使呼叫回傳錯誤，也要檢查執行狀態並保存已取得的任務紀錄。受理不明時先[查回原任務](docs/consumer-contract.md#保存與查回)，避免重複送件。

[文件導覽](docs/README.md) · [產品規格](docs/requirements/spec.md) · [設計](docs/architecture/design.md) · [維護手冊](docs/maintenance.md) · [開發規範](AGENTS.md)

## 授權

Copyright 2026 yu-zhi.chen。以 [Apache License 2.0](LICENSE) 授權，散布時請保留 [NOTICE](NOTICE)。
