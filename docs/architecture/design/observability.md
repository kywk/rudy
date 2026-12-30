# 觀測

選用方式見[執行規則](../../operations.md#日誌指標與追蹤)。`corgi` 與 `runner` 的操作名稱見 [Corgi](corgi.md) 與[統一執行](runner.md#觀測)。

公開介面見 [events.go](../../../events.go)、[observe](../../../observe/observe.go) 與 [otelobserve](../../../observe/otelobserve/otelobserve.go)。

## 何時觀測

- `Runtime.Observer` 非 nil 時，每次公開操作恰好觀測一次，在回傳前於同一 goroutine 呼叫。回呼造成 panic 時不觀測。內部步驟不另計，例如 `Wait` 的多次查件與 `Send` 的取名片只算外層一次。
- `model` 的操作名稱為 `check_connection`、`discover`、`probe`、`generate`、`stream`。`agent` 為 `check_connection`、`discover`、`send`、`stream`、`get`、`check_status`、`wait`、`cancel`、`recover`、`subscribe`。`New`、`Capabilities`、`ConfirmStop` 不觀測。
- 送件前就失敗的操作（無效請求、能力不足、紀錄不符）同樣觀測。
- 觀測器收到的 context 保留呼叫端的值，不因呼叫端取消或逾期而結束。觀測器的 panic 不攔截。
- 觀測器為 nil 時，操作結果、錯誤與請求次數均和啟用時相同。

## 欄位

- `RequestID`、`TaskID`、`SourceID`、`Kind` 為請求、結果與來源設定的原值。以任務紀錄呼叫時，`RequestID` 與 `TaskID` 採紀錄。`SourceID` 為目前來源。
- `Status` 與 `Verification` 同操作回傳的結果。`check_connection`、`discover` 兩者皆為空值，`check_status` 採回傳紀錄的狀態，`Verification` 為空值。
- `Failed` 為操作是否回傳錯誤。`ErrorKind` 為 `errors.As` 可取得的 `*rudy.Error` 分類，沒有時採可比對的 `ErrorKind`，都沒有則為零。僅因送出前取消或回呼失敗時為零。送出後取消，或模型串流中途回呼失敗而結果不明時，為 `UnknownOutcome`。回呼自行回傳 Rudy 分類時同樣採用。主要分類優先，`UnknownOutcome` 只在沒有其他分類時填入 `ErrorKind`，另以 `OutcomeUnknown` 表示。
- `Retries` 為一次操作中因暫時錯誤再次嘗試的總數，連線被拒的嘗試也計入。`Wait` 的正常輪詢不計，其中個別查件的重試要計。退避期間因期限或取消而未執行的重試不計。回呼中另外呼叫的公開操作自行計數。
- `Usage` 同結果。沒有用量的操作各欄為 `unknown`、`Value` 為 nil。以下情況視為未知：來源不是 `reported` 或 `estimated`、`Value` 為 nil、Token 為負數、成本金額不是十進位數字，或幣別不是三個大寫字母。負數成本視為折抵，予以保留。不推算總數，不合併幣別。slog 與 OpenTelemetry 觀測器直接收到這類值時採相同規則。結果本身的用量不改寫。

## slog

- 每筆觀測寫一則日誌，訊息固定為 `rudy operation`。`Failed` 為 true 時層級為 Warn，否則為 Info。以收到的 context 寫入。
- 屬性名稱為 `operation`、`source_id`、`source_kind`、`duration`、`failed`、`retries`，以及有值才出現的 `request_id`、`task_id`、`status`、`error_kind`（分類名稱）、`outcome_unknown`（僅 true）、`verification`。
- 已知用量放在群組 `usage`：`input_tokens`、`output_tokens`、`total_tokens`、`cost_amount`（字串）、`cost_currency`，各附來源 `input_tokens_source`、`output_tokens_source`、`total_tokens_source`、`cost_source`。未知的欄位與來源都不輸出，不填零。全部未知時沒有 `usage`。

## OpenTelemetry

- 儀器名稱為 `github.com/kywk/rudy`。每筆觀測建立一個 span，名稱為 `rudy.<operation>`，種類為 client，父層取自收到的 context。結束時間為觀測當下，開始時間往前推 `Duration`。`Failed` 時 span 狀態為 Error，說明為分類名稱，沒有分類則為空字串。不記錄錯誤事件。
- span 屬性為 `rudy.operation`、`rudy.source.id`、`rudy.source.kind`、`rudy.retries`，以及有值才出現的 `rudy.request.id`、`rudy.task.id`、`rudy.status`、`rudy.error.kind`、`rudy.outcome_unknown`、`rudy.verification`、`rudy.usage.input_tokens`、`rudy.usage.output_tokens`、`rudy.usage.total_tokens`、`rudy.usage.cost.amount`（字串）、`rudy.usage.cost.currency` 與各自的 `.source`（成本為 `rudy.usage.cost.source`）。
- 指標如下。共同屬性只有 `rudy.operation`、`rudy.source.id`、`rudy.source.kind`，不放請求或任務識別碼。

| 指標 | 型別與單位 | 另加的屬性 |
| --- | --- | --- |
| `rudy.operation.duration` | Float64 直方圖，`s` | 有值才出現的 `rudy.status`、`rudy.error.kind`、`rudy.outcome_unknown`、`rudy.verification`，以及一律附上的 `rudy.failed` |
| `rudy.operation.retries` | Int64 計數器，`{retry}`，大於零才加 | 無 |
| `rudy.usage.tokens` | Int64 計數器，`{token}` | `rudy.token.type`（`input`、`output`）、`rudy.usage.source` |

- 耗時直方圖建議分桶為 0.05 秒至 1800 秒，消費端可用 View 調整。Token 指標只計直連模型。Agent 任務可能重複查件，同一用量會回報多次，彙整時由消費端以任務識別碼去重。成本不轉成指標，避免失去精度或跨幣別相加。
- 只引用 OpenTelemetry API。`traces`、`metrics` 為 nil 時停用該項，兩者皆 nil 時仍回傳可用的觀測器。`Multi` 沒有可用的觀測器時同樣可呼叫。

## 去敏

輸入、指示、附件、中繼資料、標頭、憑證、模型輸出、工具參數、來源錯誤本文、網址與回呼錯誤訊息都不出現在觀測、日誌、span、指標與 Rudy 錯誤訊息中。只引用 `rudy`、`model` 或 `agent` 的程式不會連結 OpenTelemetry。
