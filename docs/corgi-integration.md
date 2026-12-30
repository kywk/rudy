# Corgi 整合契約

本文件記錄 Rudy 第一版透過 Corgi 委派的設計。直連模型及直連 Agent 均可獨立運作。共用的送件、查回、取消與結果驗證規則見[消費端呼叫契約](consumer-contract.md)。

## 選擇專案

| 部署方式 | 消費端指定 | Rudy 負責 |
| --- | --- | --- |
| 使用既有專案 | Gateway、Project、發布別名 | 核對指定專案及發布目標，直接使用該專案 |
| 工作區對應子專案 | Gateway、母專案、穩定的外部專案識別碼及發布別名 | 查找並核對子專案，在消費端明確要求時建立，防止重複建案 |

### 建立與查回子專案

1. 消費端決定哪個工作區需要子專案，以及何時啟用。驗證設定、連線檢查及一般探索都不建立子專案。
2. Rudy 透過官方 SDK 在指定母專案下依 `externalProjectId` 查找。已有相符子專案時核對並沿用其正式 Project ID。
3. 確認尚未建立、具備權限且消費端已明確要求建立時，才送出建案請求。同一次建立操作沿用相同的冪等鍵與內容。
4. 建案回應遺失時，先查回原操作對應的子專案。若無法確認唯一的對應關係，回報未確認，不另建一案。

消費端保存工作區與子專案的對應。外部識別碼用於查找，執行時使用核對過的正式子專案 ID。子專案無法使用時，Rudy 不自行切回母專案送件。

## 探索與派工

Rudy 透過官方 SDK 處理目錄分頁、快取與依發布別名查詢，取得可用狀態、Agent 名片、能力、業務契約及實際呼叫目的地。快取按身分與 Project 隔離。切換憑證或專案後，不得沿用其他身分或專案的探索結果。

| 查詢結果 | 新派工 | 已有任務 |
| --- | --- | --- |
| `available` | 核對目標、名片、必要能力、業務契約與授權後才可送件 | 依原任務紀錄與當下權限操作 |
| `paused` 或狀態不明 | 禁止送件 | 保留原紀錄，依權限查件或要求取消 |

例如，昨天送出的任務仍在執行，今天管理員暫停同一個發布別名。Rudy 應拒絕新工作，並允許仍具查詢權限的消費端查回昨天的任務。取得查詢權限不代表可取消該任務。

### 使用方式

[`corgi`](../corgi/client.go) 套件提供專案、探索與[受管任務](#受管任務)。

```go
client, err := corgi.New(source)
if err != nil {
    return err
}
sub, err := client.EnsureSubproject(ctx, corgi.SubprojectRequest{Name: name, IdempotencyKey: savedKey})
if err != nil {
    return err
}
target, err := client.Resolve(ctx)
```

| 操作 | 用途 |
| --- | --- |
| `CheckConnection` | 核對連線與專案權限 |
| `Discover` | 列出專案內的發布目標、狀態與業務契約 |
| `FindSubproject` | 依外部識別碼查找，不建立 |
| `EnsureSubproject` | 沿用既有子專案，不存在時建立一次。只有這項操作會建立 |
| `Resolve` | 核對發布別名、名片簽章與目的地，只回傳可接新工作的目標 |

- `ProjectID` 與 `ParentProjectID` 須填正式識別碼，不可用 Slug。
- 先保存名稱與冪等鍵再建立。錯誤符合 `rudy.UnknownOutcome` 時可能已經建立，以相同請求再呼叫即會先查回。
- 目標不能接新工作時，以 `rudy.Error.SourceCode` 區分暫停、封存、停用與尚未建立。
- `Discover` 與 `Resolve` 提供業務契約原文，`Send` 與 `Stream` 送件前以它驗證輸入。

完整流程見[子專案範例](../examples/corgi/provision.go)，詳細約定見[專案與探索設計](architecture/design/corgi.md#專案與探索)。

## 受管任務

```go
result, err := client.Send(ctx, req)
if result.Task != nil {
    // 先保存，再處理 err。結果不明時只能查回，不可重送。
    if saveErr := save(ctx, *result.Task); saveErr != nil {
        return saveErr
    }
}
```

| 操作 | 用途 |
| --- | --- |
| `Send`、`Stream` | 重新核對目標後至多送出一次。`Stream` 另交付事件 |
| `Get`、`CheckStatus`、`Wait`、`Subscribe` | 依紀錄查件、等待或重新訂閱。`CheckStatus` 不驗證回條 |
| `Recover` | 送件回應遺失時，依訊息識別碼查回 |
| `Cancel`、`ConfirmStop` | 要求取消一次，再查詢程序停止與資源釋放的證據 |

- 除 `Send` 與 `Stream` 外，操作依任務紀錄進行，別名暫停不影響。仍由 Gateway 依目前憑證決定是否授權。
- 預設政策要求 `Verification.Status` 為 `verified`。若明確選用其他[回條政策](consumer-contract.md#結果驗證與執行回條)，仍須核對未驗證原因。`Status` 為 `completed` 不代表回條有效。原因為 `receipt_keys_unavailable` 時可再次查件。
- 回條只涵蓋一個 JSON 片段。Agent 應以單一 JSON 交付成果，另附文字或檔案時不算完整驗證。
- 目標設有業務契約時，送件前驗證輸入，不符為 `input_contract_mismatch`。將指示放入 JSON 輸入，不使用 `Instruction` 或附件，否則 Agent 收到的輸入會變成 `{"parts": […]}`。`Metadata` 不會轉交，Rudy 會在送件前拒絕。
- 用量由 Agent 自行回報，不受回條保護。沒有回報、失敗或取消時為未知。同一任務可能多次回報，以任務識別碼去重。
- 取消成功不代表程序已停止。`ProcessStopped` 與 `ResourcesReleased` 為 nil 時表示仍待確認。
- 由直連 Agent 執行的受管任務無法依訊息識別碼查回，也沒有停止證據。

完整流程見[受管任務範例](../examples/corgi/task.go)，詳細約定見[受管任務設計](architecture/design/corgi.md#受管任務)。

## 名片與執行回條

送件前，Rudy 以受信任 Gateway 的金鑰驗證 Agent 名片簽章，核對專案、別名及目的地。名片宣告不能擴大消費端核准的範圍。

取得成果後，Corgi 管道預設要求有效執行回條。Rudy 透過官方 SDK 核對回條、任務識別碼及原始輸出位元組，避免重新編碼 JSON 改變驗證內容。回條驗證結果與任務狀態分開回報，詳見[執行與驗證的決策](adr/0007-execution-and-verification.md)。

官方 SDK 的共用能力缺口依[上游優先原則](adr/0003-corgi-sdk.md)處理。
