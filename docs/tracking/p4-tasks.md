# P4 受管任務

RU-15 由本機 main `f997cc9` 開始，整合分支 `feature/ru-15`。使用者於 2026-12-24 決定由 Corgi 上游補上逐任務用量與暫停時查回，並同意推送。Corgi 官方 SDK 固定為 [`fef9d837`](corgi-rc1.md)。只用合成資料。

## 派工

| 工作樹 | 寫入範圍 | 負責 | 案例 |
| --- | --- | --- | --- |
| ru-15-impl | `corgi/`、`internal/a2a/`（只增加共用入口）、`examples/corgi/` | Claude Opus 5.6 實作 | A10、A11、A12、A16、A18 |
| ru-15-checks | `tests/corgi/` | Claude Sonnet 5.6 依契約撰寫黑箱驗收，不讀實作 | 同上 |

`rudytest/`、`go.mod`、文件與合流由 PM 維護。

## 結果

RU-15 於 2026-12-24 通過。Go 1.26.12 整包競態測試與 Go 1.27.4 整包測試均通過，另有 `go vet`、格式、相依差異與模組校驗。Go 1.26.0 以獨立外部模組執行[受管任務範例](../../examples/corgi/task.go)的測試。測試主機為本機 macOS arm64，未使用 Docker。

| 提交 | 內容 |
| --- | --- |
| `33ae994`、`3bd06a6` | SDK 版本、模擬 Gateway 用量、介面樁與行為約定 |
| `4a49096` | 受管任務實作 |
| `9d150fd` | 黑箱驗收 |

- **獨立驗收**　[tests/corgi](../../tests/corgi) 的任務案例由未讀實作的驗收者撰寫，首次對實作執行即全數通過。驗收者在參考實作植入 95 項缺陷，全部抓到。
- **PM 複核**　另對實作植入 37 項，黑箱抓到 35 項。其餘 2 項為模擬服務不會產生的內容，已補套件測試並確認抓到。合流後移除與黑箱重複的套件測試，`corgi` 合併語句涵蓋率 97.2%。
- **官方 SDK**　以 `fef9d837` 重跑 [RU-13 契約案例](../../tests/ru13)與[模擬服務案例](../../tests/rudytest)，全部通過。
- **獨立性**　根套件、`model`、`agent` 與 `observe` 不連結 Corgi SDK。
- **測試環境**　整套 `tests/corgi` 每次約開 3,300 條連線。同時重複執行曾耗盡 macOS 臨時埠，連未改動的實作也會連線失敗。受影響的植入結果未採計，改以低並行、限定案例並先驗證基準的方式重做。

SDK 已改用[正式模組路徑](corgi-rc1.md#正式模組路徑)，重跑時不必映射來源。

## 未驗與限制

- 未連真實 Gateway，也未驗 Corgi 路徑的 TLS、代理與 mTLS 組合，由 RU-20 驗收。
- 回覆與事件沒有大小上限。輸出結構與業務契約由 [RU-16](p5-run.md) 驗證。
- 停止時間以本機時鐘判斷是否過晚。消費端時鐘落後 Gateway 時，證據會暫時不採用，之後再查即可。
- 由直連 Agent 執行的受管任務無法依訊息識別碼查回，也沒有停止證據。

## 行為約定

沒有另外說明的規則，沿用 [P3](p3.md#行為約定) 的任務語意、[P4](p4.md#行為約定) 的來源與傳輸規則，以及 [P5](p5.md#觀測約定) 的觀測規則。

### 共同規則

- 任務操作先在本機核對請求或紀錄。不符時零連線，不取憑證。
- 每次公開操作取得一次憑證。`Wait` 每次查件重新取得。串流結束後的查件與驗證也重新取得，因此長時間等待期間輪替的憑證會生效。
- A2A 錯誤本文有具名原因時，分類與 `SourceCode` 同 P3。其他錯誤依 P4 採用 problem `type`。
- `Send`、`Stream`、`Cancel` 至多送出一次。其餘皆為唯讀，可依共用規則重試。
- 錯誤訊息與觀測不含內容、憑證、網址或來源錯誤本文。

### 送件

- 請求核對同 P3，另有兩項：`MessageID` 含 NUL 字元為 `InvalidRequest`。`Metadata` 非空為 `UnsupportedCapability`，因為 Gateway 不會轉交訊息的中繼資料。兩者皆為 `not_sent`。
- 每次送件都先執行 `Resolve` 的完整核對，失敗即為 `not_sent`，錯誤相同，`Task` 為 nil。
- 附件類型須符合名片的 `InputModes`。名片列出 `application/octet-stream` 時接受任何類型，沒有列出任何類型時不判斷。不符為 `UnsupportedCapability`。
- 片段順序同 P3，要求 `returnImmediately`。只有一個 JSON 或文字片段時，Gateway 以它作為任務輸入，文字為 `{"text": …}`。有多個片段時為 `{"parts": […]}`。目標設有業務契約時，消費端應將指示放入 JSON，不使用 `Instruction`。
- 送件結果的分類同 P3。同一 `MessageID` 內容不同時為 `rejected`、`InvalidRequest`。
- 受管送件一律回覆任務。回覆立即訊息視為 `InvalidResponse` 與 `UnknownOutcome`，狀態為 `unknown`。
- 紀錄的 `Target` 為 `Resolve` 的結果，來源 ID 與版本取自目前來源。

### 使用紀錄

- 來源 ID 不同，或缺少 `TaskID`（`Recover` 除外）為 `InvalidRequest`。`Recover` 兩個識別碼都沒有時同樣為 `InvalidRequest`。
- 種類不是 Corgi、協定不是 HTTP+JSON、`Gateway` 與目前來源的 `Endpoint` 不同，或 `Endpoint` 不等於由 `Gateway`、`ProjectID`、`Alias` 組成的介面網址，為 `EndpointDenied`。除 Gateway 結尾斜線外逐字比對。識別碼不能放入路徑時同樣為 `EndpointDenied`。
- 專案與別名以紀錄為準。來源設定後來改用其他專案、別名或版本時，仍以目前憑證向原 Gateway 的原目標操作，由 Gateway 決定是否授權。不查子專案，不執行 `Resolve`，不取名片，因此別名暫停不影響。
- 回覆的任務識別碼不符為 `InvalidResponse`，不採用內容。

### 完成後的成果

- 只有查件的回覆作為最後成果。`Send`、`Cancel` 或串流得知任務 `completed` 時，另外查件一次。
- 該次查件失敗時，回傳 `completed`、已取得的內容與紀錄，回條維持 `unverified`，並附上查件的錯誤，不含 `UnknownOutcome`。該次查件若尚未顯示完成，保留 `completed` 並回 `InvalidResponse`。
- `Text`、`Data` 與 `Metadata` 規則同 P3，數值保留原文。全部成果只有一個片段且為 JSON 時，`RawOutput` 為該片段的原始位元組，可搭配 `Receipt` 離線重驗。其他情況為 `artifacts` 陣列原文。
- `Receipt` 為 metadata 中 receipt/v1 的原始 JSON，沒有則為空，任何政策下都保留。

### 回條驗證

只驗證 `completed` 的任務。其他狀態各項維持 `unverified`、原因為空，不取公鑰。驗證結果不產生錯誤，也不改變 `Status`。

| 情況 | `required`（預設） | `if_present` | `disabled` |
| --- | --- | --- | --- |
| 沒有回條 | `failed`、`receipt_missing` | `unverified`、`receipt_missing` | `unverified`、`receipt_disabled` |
| 唯一片段為 JSON 且回條符合 | `verified` | `verified` | 同上 |
| 回條符合其中一個 JSON 片段，另有其他片段 | `failed`、`receipt_partial` | `unverified`、`receipt_partial` | 同上 |
| 簽章、任務、欄位或摘要不符，或沒有 JSON 片段 | `failed`、`invalid_receipt` | `failed`、`invalid_receipt` | 同上 |
| 有回條但無法取得公鑰 | `unverified`、`receipt_keys_unavailable` | 同左 | 同上 |

- `Verification.Receipt` 與整體的狀態及原因相同。`Schema` 由 [RU-16](p5-run.md#結構驗證) 驗證。
- 有回條且政策不是 `disabled` 時，每次操作最多取一次公鑰，採 `Query` 期限並可重試，不跨操作快取。公鑰集合為空視為 `invalid_receipt`。
- 呼叫端在取公鑰期間取消時，仍回傳成果與 `receipt_keys_unavailable`，不附錯誤。
- 驗證通過後，紀錄的 `Target.AgentID` 為回條的 `agentId`。
- `CheckStatus` 不取公鑰，不驗證，也不因回條改變 `AgentID`。

### 用量

- 只採 usage/v1 的內容，來源標為 `reported`。Agent 沒有回報的 Token 數為未知，回報 0 則為 0。`TotalTokens` 一律未知，不自行加總。
- 金額須為十進位數字，幣別須為三個大寫字母，否則成本為未知，其他欄位不受影響。
- 沒有紀錄或官方 SDK 視為不可讀時，全部未知。Gateway 的紀錄一定同時帶有金額與幣別，缺少任一項時 SDK 視為不可讀。失敗與取消的任務沒有用量。
- 模型名稱與執行識別碼保留在 `Metadata` 的原文。用量由 Agent 自行回報，不在回條涵蓋範圍內。

### 等待、取消與停止

- `Wait` 的間隔、停止條件與錯誤同 P3。回條只在結束後驗證一次。
- `Cancel` 同 P3。回覆不作為停止證據。
- 查件得到 `cancelled` 且帶有 stop/v1 時核對證據：任務識別碼相符，`attemptId` 與 `agentId` 非空，紀錄已有 `AgentID` 時須相同，各時間為正整數、依取消、停止、釋放的順序不遞減，且不晚於本機時間。任何一項不符即整份不採用，不附錯誤。
- 有停止時間時 `ProcessStopped` 為 true。另有釋放時間且官方 `ConfirmedStop` 成立時 `ResourcesReleased` 為 true。有釋放時間但沒有停止時間視為不符。沒有證據的欄位維持 nil，不填 false。紀錄中已為 true 的欄位不會退回。
- 缺少取消時間視為不符。只有取消時間的證據仍可採用，停止欄位維持 nil。採用證據時，紀錄的 `Target.AgentID` 為證據的 `agentId`，`CheckStatus` 亦同。證據不改變 `CancelAccepted`。
- `ConfirmStop` 查件一次，回傳更新後的證據。尚未取消或證據不全時不附錯誤，查件失敗時回傳紀錄原有的證據與該錯誤。
- `Get`、`CheckStatus`、`Wait` 與 `Recover` 也會更新紀錄中的停止證據。

### 查回

- 有 `TaskID` 時同 `Get`，沒有時以 `RecoverTask` 依 `MessageID` 查回，不取名片。
- 找到後以取得的識別碼查件，結果同 `Get`，紀錄補上 `TaskID`。查件失敗時狀態為 `accepted`，保留 `TaskID`，錯誤不含 `UnknownOutcome`。
- 查無時為 `unknown`，錯誤符合 `UnknownOutcome`，`SourceCode` 為 `message_not_found`。不查列表，不重送。
- 取不到憑證、查詢失敗、缺少回顯或回覆矛盾時為 `unknown`，錯誤同時符合原分類與 `UnknownOutcome`。
- 由直連 Agent 執行的受管任務不記錄訊息識別碼，無法查回。

### 串流

- 規則同 P3 的事件與中斷恢復，另依本頁送件規則核對。名片未宣告 `streaming`，或設定 `RemoteDeadline`，為 `UnsupportedCapability`、`not_sent`。
- 使用官方 SDK 的 `StreamMessage`、`SubscribeToTask` 與 `NextRaw`。`Raw` 為事件的原文，多行 `data` 以換行合併。
- 串流只交付事件。任務結束後查件一次，以其結果作為回傳內容，因此回條、用量、停止證據與原始成果都與 `Get` 相同。查件失敗的處理同「完成後的成果」，其他結束狀態亦同。
- 停在需要輸入或授權、中途中斷，或回呼失敗時，不查件，規則同 P3。最後一筆事件的回呼失敗亦同，紀錄已含任務識別碼，可再查件。
- 收到立即訊息事件而尚無任務時，為 `InvalidResponse` 與 `UnknownOutcome`。
- 未以空行結束的最後一筆事件不採用。

### 觀測

- 操作名稱為 `send`、`stream`、`subscribe`、`get`、`check_status`、`wait`、`cancel`、`confirm_stop`、`recover`。每次公開操作觀測一次，內含的 `Resolve`、查件與取公鑰不另計。
- `check_status` 與 `confirm_stop` 只帶任務狀態，不帶用量與驗證結果。
- 同一任務可能多次回報相同用量，由消費端以任務識別碼去重。
