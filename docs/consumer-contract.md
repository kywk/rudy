# 消費端呼叫契約

本文件說明消費端如何呼叫 Rudy。根套件提供[共用契約](../contract.go)、[來源設定](../source.go)、[事件與觀測](../events.go)及[錯誤分類](../errors.go)。三種管道分別由 [`model`](../model/client.go)、[`agent`](../agent/client.go) 與 [`corgi`](../corgi/client.go) 套件提供，[`runner`](../runner/runner.go) 提供統一執行入口。用語見[領域詞彙](../GLOSSARY.md)。

`v1.0.0-rc.1` 沿用 `v0.2.0` 的[公開介面與格式](release.md#相容範圍)。既有 `TaskRecord` 可用原來源版本、目的地與當下授權接續。儲存的任務應容許未知鍵，設定檔仍應嚴格驗證。

## Go 呼叫邊界

業務程式只需依賴 `github.com/kywk/rudy` 的下列介面，由組裝端注入 `runner.Runner{}`。可先用 `source.Validate()` 在本機檢查選定的來源。完整的[消費端範例](../examples/contract/consumer.go)可從外部模組編譯。

```go
type Runner interface {
    Run(context.Context, Source, Request, RunOptions) (Result, error)
}
```

`RunOptions.OnTask` 在等待前同步保存 `TaskRecord`，`OnEvent` 接收可能含業務內容的串流事件。兩者回傳錯誤都不代表遠端已停止。只將去敏後的 `Observation` 交給觀測器。取得錯誤時仍要讀取 `Result.Status` 和已知的任務紀錄，用 `errors.Is(err, rudy.UnknownOutcome)` 辨識未知受理，透過 `errors.As` 取得 `*rudy.Error` 的來源資訊。

## 選擇呼叫介面

| 使用情境 | Rudy 負責 | 消費端負責 |
| --- | --- | --- |
| 多個來源使用相同的業務輸入與輸出契約 | 透過統一的 `Run` 呼叫指定來源 | 選擇相容來源，準備輸入並核對業務結果 |
| 模型要求呼叫工具 | 處理單輪模型請求與回應，包含工具定義及模型提出的工具呼叫要求 | 核對授權、執行工具、控管預算並決定下一輪 |
| Agent 工作可能跨程序重啟 | 提供送件、查件、等待、取消與依能力查回的操作 | 保存紀錄、接續追蹤並決定是否重新派工 |

例如，兩個來源若都接受同一則問題且回傳純文字答案，消費端可保留原本的 `Run` 呼叫，只修改來源設定。若新 Agent 還要求提供工單編號，消費端須先處理這項契約差異。

### 等待結果或自行追蹤

`Run` 預設等待最終結果。來源直接回覆時，Rudy 處理該次回覆。Agent 若先回傳任務編號，Rudy 在開始等待前呼叫消費端提供的回呼，讓消費端先保存任務紀錄。若消費端要自行安排查件時間，可用 `Send` 取得首次回覆，再視需要呼叫 `Get` 或 `Wait`。

### 統一執行

```go
result, err := runner.Runner{}.Run(ctx, source, request, rudy.RunOptions{OnTask: store.Save})
if err != nil {
    // 先保存 result.Status 與 result.Task。已完成但驗證失敗，或結果不明時，都不可直接重送。
    return err
}
if result.Status != rudy.StatusCompleted {
    // 來源確認失敗、取消或拒絕時不附錯誤。
    return errNotCompleted
}
```

- 錯誤為 nil 且狀態為 `completed` 時，成果符合 `OutputSchema` 與設定的回條政策。政策允許缺少回條時，`Verification.Status` 仍為 `unverified`。
- 提供 `OnEvent` 時要求串流，來源不支援就回報 `UnsupportedCapability`，不降級。取得任務編號前失聯，`Run` 不自行查回。
- 已取得任務編號且仍為 `accepted` 時，串流因 `Unavailable` 或 `Timeout` 中斷，改在剩餘等待期限內查件，不再交付事件。呼叫端已取消或回呼失敗時不接手查件。
- 提供 `OnTask` 時，有任務編號就同步呼叫一次，即使送件回覆已是終態。無編號不呼叫。回呼失敗時傳回當下結果與錯誤，不繼續等待、取消或重送。
- 外部 Agent 送件回覆含已完成的任務編號但缺少成果時，保存後補查一次 `Get` 再驗證。這項唯讀操作仍適用[重試規則](operations.md#自動重試)。查件失敗時保留 `completed` 與任務紀錄並回傳錯誤，不可重送。
- 程序重啟後以 `agent` 或 `corgi` 的 `Recover`、`Wait` 接續。任務紀錄不含 Schema，取得成果後另以 `rudy.VerifyOutput` 驗證，並檢查回條結果。
- 模型拒答或要求工具時，`Run` 保留 `completed` 並回報 `InvalidResponse`，代碼為 `refusal` 或 `tool_calls`。需要工具的工作改用 `model` 套件。
- `runner` 也提供 `CheckConnection`、`Discover`、`Capabilities` 與 `Probe`，供管理介面以同一方式檢查來源。

流程見[切換來源範例](../examples/runner/report.go)，預期結果見[統一入口測試](../tests/runner)。

## 共用輸入與輸出

欄位依呼叫情境與來源能力選用。當來源無法滿足必要條件時，Rudy 明確回報缺少的能力，不擅自略過附件或放寬輸出格式。

| 請求欄位 | 語意 |
| --- | --- |
| `RequestID` | 消費端用來辨識這次操作的識別碼 |
| `MessageID` | 訊息識別碼，送件前固定並保存。外部 Agent 與 Corgi 必填，模型不使用 |
| `Instruction` | 任務指示 |
| `Input` | `Text` 或 `JSON` 擇一提供 |
| `OutputSchema` | 預期輸出的 JSON Schema |
| `Attachments` | 圖片及其他附件 |
| `Metadata` | 額外業務資訊 |

| 結果欄位 | 語意 |
| --- | --- |
| `Status` | 來源已確認的呼叫或任務執行狀態，與結果驗證分開 |
| `Verification` | 結果驗證狀態與原因，包含回條是否通過驗證 |
| `Text` | 文字結果 |
| `Data` | 結構化結果 |
| `RawOutput` | 來源成果的原始位元組。需要重驗回條時保存這一項，`Data` 經 JSON 編碼後空白與跳脫字元可能改變 |
| `Usage` | Token 數、成本、幣別與各項數值的來源 |
| `TaskID` | 遠端任務識別碼，直接回覆時可能沒有 |
| `Task` | 可保存的任務紀錄，直接回覆時為 nil |
| `Receipt` | 來源提供的執行回條 |
| `Metadata` | 其他回傳資訊 |

### 結構驗證

指定 `OutputSchema` 時須提供可編譯的 JSON 物件。無效時在連線前回報 `InvalidRequest` 與 `not_sent`。沒有指定 `$schema` 時採 Draft 2020-12，不讀取外部文件，`pattern` 採 Go 正規表示式。專用介面送件時同樣驗證。端點只支援 JSON 物件模式時，在來源宣告 `CapabilityJSONObject`：Rudy 要求端點回傳 JSON 物件，不送出 Schema，仍在本機驗證，輸出格式須寫在指示中。

已完成的成果先驗 `Data`，長度為零時才改驗 `Text`。沒有有效 JSON 回報 `InvalidResponse`（`invalid_output`），格式不符回報 `VerificationFailed`（`output_schema_mismatch`）。兩者保留執行狀態和原始成果，不再推論。結構通過只表示 `Verification.Schema` 通過。

## 串流與協定

消費端可選擇訂閱串流事件。Rudy 提供共用的基本事件格式，並保留各協定特有的資訊。

| 管道 | 行為 |
| --- | --- |
| 直連模型 | 支援文字與工具呼叫的串流輸出，工具仍由消費端執行 |
| 直連 Agent | 支援 A2A 1.0 的 HTTP+JSON 與 JSON-RPC，依來源能力訂閱 SSE 任務事件 |
| 透過 Corgi 委派 | 使用 Corgi 官方 Go SDK 的串流事件 |

不使用串流時，消費端可採一般請求或查件。Agent 的事件串流中斷時，不能據此判定任務失敗或重新送件。已取得任務識別碼時，可向原來源查詢狀態。

不承諾相容舊版 A2A。

## 來源設定與憑證

Rudy 定義共用的來源設定結構、欄位語意及驗證規則。消費端決定如何保存與載入設定，可從資料庫、設定檔、環境變數或管理介面轉入。

| 管道 | 設定內容舉例 |
| --- | --- |
| 直連模型 | 模型端點、協定、模型名稱 |
| 直連 Agent | 已核准的 A2A 端點 |
| 透過 Corgi 委派 | Gateway 位址、Project、發布別名 |

來源設定可以包含憑證參照。消費端可注入憑證解析器，Rudy 在需要向來源發出請求時才取得憑證。用 `rudy.EnvResolver{}` 將 `CredentialRef` 當作環境變數名稱，或注入唯讀的 `rudy.MemoryResolver`。也能自訂 `Resolve(context.Context, string) (string, error)`。憑證的保存與管理由消費端負責。

```go
source := rudy.Source{
    ID: "summary", Version: "1", Kind: rudy.SourceModel,
    Endpoint: "https://model.example.com/v1", Protocol: rudy.Responses,
    Model: "sample", CredentialRef: "MODEL_API_KEY",
}
if err := source.Validate(); err != nil {
    return err
}
source.Runtime.Credentials = rudy.EnvResolver{}
```

`Runtime` 不參與 JSON 序列化。其餘欄位的 JSON 鍵等於 Go 欄位名稱，期限為奈秒整數，例如 `"Send": 10000000000` 是 10 秒。從檔案載入時使用 `DisallowUnknownFields`，避免拼錯欄位而失去安全限制。設定中的來源 ID 與版本都要提供，載入後再注入程序內的解析器、憑證與觀測器。模型需指定模型名稱與協定。直連 Agent 可在名片核對後決定協定。Corgi 需要發布別名，另擇一指定既有專案或母專案與外部專案識別碼。

企業內網、代理伺服器、自訂憑證及傳輸設定均適用[連線與執行規則](operations.md)。通過設定格式驗證後，實際連線時仍須核對目的地。

## 來源管理操作

| 操作 | 用途 |
| --- | --- |
| `Validate` | 在本機檢查設定格式與欄位組合 |
| `CheckConnection` | 檢查連線與身分，不發起推論或委派任務 |
| `Discover` | 列出可探索的模型或 Agent |
| `Capabilities` | 模型回傳設定宣告的能力，Agent 和 Corgi 依核對過的名片回報串流能力 |
| `Probe` | 先驗證設定。模型發出一次實際推論，可能產生費用。直連 Agent 和 Corgi 回報 `UnsupportedCapability`，不連線 |

各管道依來源實際能力提供操作。若端點只能透過推論確認可用性，連線檢查不得自行改成試跑。

### 直連模型

`model.New(source)` 只檢查設定。OpenAI 相容端點沒有可靠的能力查詢，消費端須在 `Source.Capabilities` 宣告已確認的能力。未宣告就使用時，送件前回報 `UnsupportedCapability`。

```go
source.Capabilities = []rudy.Capability{rudy.CapabilityStreaming, rudy.CapabilityTools}
client, err := model.New(source)
if err != nil {
    return err
}
reply, err := client.Stream(ctx, model.Request{Request: request, Tools: tools}, onEvent)
```

| 操作 | 送出的請求 |
| --- | --- |
| `CheckConnection`、`Discover` | 只讀取模型清單。端點未提供時回報 `UnsupportedCapability` |
| `Probe` | 一次最小推論，可能產生費用 |
| `Generate`、`Stream` | 一次推論，任何錯誤都不自動重送 |

- 先檢查 `error` 與 `Status`，再檢查 `Refusal`，最後才採用 `Text` 或 `ToolCalls`。模型拒答屬已完成的回覆，不回傳錯誤。
- 連線後無法確認結果時，狀態為 `unknown`，錯誤符合 `rudy.UnknownOutcome`。已收到的部分文字與工具參數可能不完整，不可據此執行工具。
- `ToolCall.Arguments` 保留模型原文。消費端核對授權與參數後執行，將結果放入 `Turns`，自行決定是否送下一輪。後續的使用者訊息放在 `Turn.Input`，排在同一輪的回覆與工具結果之後。可參考[串流與工具範例](../examples/model/conversation.go)。
- `Metadata` 及圖片、PDF 以外的附件沒有對應欄位，會明確拒絕。

狀態、事件與終止判斷的完整約定見[直連模型設計](architecture/design/model.md)。

### Agent 名片與信任範圍

消費端決定信任哪些來源，Rudy 依來源設定核對 Agent 名片及呼叫目的地。

| 管道 | 信任依據 |
| --- | --- |
| 直連 Agent | 依設定驗證名片簽章、比對預先核准的名片摘要，或限用明確核准的端點 |
| 透過 Corgi 委派 | 使用受信任 Gateway 的金鑰驗證名片簽章，並核對目的地 |

名片不得擴大既有授權。例如，名片列出另一個未核准的網址時，Rudy 不得轉往該處送件。若設定僅核准端點，不能宣稱名片已通過簽章驗證。Corgi 的子專案與探索規則見 [Corgi 整合契約](corgi-integration.md)。

## Agent 任務

| 操作 | 用途 |
| --- | --- |
| `Send` | 向選定的 Agent 送件 |
| `Get` | 使用已知的任務識別碼查詢原任務 |
| `Wait` | 等待原任務的結果，呼叫端可中斷等待 |
| `Cancel` | 向來源提出取消原任務的要求 |
| `CheckStatus` | 核對遠端任務的目前狀態 |
| `ConfirmStop` | 依來源能力分別核對執行程序停止與資源回收 |
| `Recover` | 當來源支援時，依原訊息識別碼查回任務 |

### 直連 Agent

`agent.New(source)` 只檢查設定。`Protocol` 空白時依名片選擇繫結，`Stream` 一律先取得並核對名片。

```go
client, err := agent.New(source)
if err != nil {
    return err
}
result, err := client.Stream(ctx, request, rudy.RunOptions{OnTask: store.Save, OnEvent: show})
```

- 送件前先以 `MessageID` 保存待確認紀錄，在 `OnTask` 更新任務識別碼。之後中斷時以 `Get`、`Wait` 或 `Subscribe` 接續，不重新送件。
- 錯誤符合 `rudy.UnknownOutcome` 且沒有任務識別碼時，A2A 1.0 無法查回，須由人員確認。
- 來源要求補充輸入或授權時，等待與串流會停止，回報 `UnsupportedCapability`，狀態仍為 `accepted`。
- `Cancel` 至多送出一次，結果不明時先查件。`ConfirmStop` 沒有標準證據可用，不會推定程序已停止。

流程見[任務保存與接續範例](../examples/agent/task.go)，完整約定見[直連 Agent 設計](architecture/design/agent.md)。

### 保存與查回

Rudy 提供可由消費端保存的任務紀錄，包含原來源、來源版本、目標、原訊息識別碼、已取得的任務識別碼及執行狀態。紀錄不含明文憑證。以 JSON 保存時鍵等於 Go 欄位名稱，讀取時須容許未知的鍵。保存格式的承諾見[相容範圍](release.md#相容範圍)。

任務紀錄須在三個時間點保存：

1. **送件前**　保存狀態為 `unknown` 的紀錄，包含固定的 `MessageID`。Corgi 另以 `Resolve` 取得目標一併保存，否則程序在收到回覆前中斷時無法查回。做法見[受管任務範例](../examples/corgi/task.go)。
2. **取得任務編號時**　保存 `OnTask` 提供的紀錄。
3. **呼叫返回時**　保存 `Result.Task`，包含發生錯誤的情況。結果不明時不會呼叫 `OnTask`，紀錄只在這裡。

程序重啟後，先核對原始目的地及當下授權。已知任務識別碼時可直接查件。若送件回應遺失且缺少任務識別碼，可依來源能力查回。無法確認受理情況時，保留結果不明的狀態。

例如，任務送到 Gateway A 時使用來源版本 12。管理員隨後將同名來源改指 Gateway B，版本升為 13。即使兩邊的發布別名相同，Rudy 也不得改向 Gateway B 查件或取消。若原授權已撤銷，不能僅憑舊紀錄存取原任務。

### 中斷等待、取消與停止查證

本機等待逾時或呼叫端取消 `context` 時，Rudy 中斷等待，不自動發出 `Cancel`。消費端明確要求取消後，以下四項事實分別記錄。

| 已確認的事實 | 仍須另外確認的事項 |
| --- | --- |
| 遠端已接受取消要求 | 任務是否進入取消終態 |
| 任務已進入 `cancelled` 終態 | 遠端執行程序是否停止 |
| 執行程序已停止 | 占用的執行資源是否釋放 |
| 執行資源已回收 | 是否允許另行派工，仍由消費端決定 |

若來源未提供停止或回收的證據，對應項目保留為未確認。不得從取消回覆推定程序已停止或資源已回收。

## 呼叫狀態

| 狀態 | 可確認的事實 |
| --- | --- |
| `not_sent` | 確認請求尚未送出 |
| `rejected` | 來源已明確拒絕請求 |
| `accepted` | 來源已確認受理 |
| `completed` | 工作已完成 |
| `failed` | 已確認執行失敗 |
| `cancelled` | 已確認任務取消 |
| `unknown` | 無法確認是否受理或執行結果 |

送件逾時或連線中斷本身無法證明請求未送出。Rudy 不自動重新派工，是否重送或改用其他來源由消費端決定。

呼叫端可依[錯誤分類與重試規則](operations.md)判斷下一步。例如，查件逾時代表本次查詢未取得結果。已知的任務識別碼與先前確認的受理紀錄仍可用來接續追蹤。

## 結果驗證與執行回條

遠端已完成工作，執行回條卻驗證失敗時，保留執行狀態與驗證原因。以下為示意結果。

```yaml
status: completed
verification:
  status: failed
  reason: invalid_receipt
```

這次工作已執行，成果未通過回條驗證。Rudy 不把執行狀態改寫成 `failed`，也不重新派工。

| 回條政策 | 沒有回條 | 有回條 |
| --- | --- | --- |
| `required` | 未通過驗證 | 必須通過驗證 |
| `if_present` | 政策允許缺少回條，明示未驗證 | 只涵蓋部分成果時標為未驗證。竄改或無法取得公鑰時，`Run` 回報錯誤 |
| `disabled` | 明示未驗證 | 略過回條驗證，明示未驗證 |

回條與結構都未通過時，`Run` 優先回傳回條錯誤，兩項檢查結果都保留。

透過 Corgi 委派預設採 `required`，直連 Agent 預設採 `if_present`，直連模型不適用回條政策。未辨識格式、缺少回條、略過驗證及驗證失敗都不得標為已驗證。消費端若允許採用未驗證的成果，須明確設定。A2A 1.0 沒有標準回條，直連 Agent 設為 `required` 時送件前即拒絕。回條有效仍須通過消費端的業務與授權檢查。

## 用量與成本

Rudy 統一呈現三種管道的用量，逐項標示數值的來源。Rudy 目前只提供來源回報的數值，不自行估算，`Estimated` 保留給消費端與日後的來源。Corgi 提供 `usage/v1` 時，依契約取用該次工作回報的數值。

| 資訊 | 表示方式 |
| --- | --- |
| 輸入、輸出及總用量 | 各以 Token 為單位 |
| 成本 | 金額搭配幣別，保留原幣別 |
| 數值來源 | 標明由來源回報、估算或未知 |

例如，Gateway 回報輸入 1,250、輸出 320、共 1,570 個 Token，未回報費用，也沒有估算值。三項 Token 數可記為來源回報，成本保留未知，不填零。費率表、預算扣抵、額度管理及跨幣別換算由消費端負責。
