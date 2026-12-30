# Corgi 委派

沒有另外說明時，任務語意同[直連 Agent](agent.md)，共用機制見[設計總覽](../design.md)，使用方式見 [Corgi 整合契約](../../corgi-integration.md)。

公開介面見 [client.go](../../../corgi/client.go)。

## 專案與探索

### 設定與請求

- `New` 零連線、不取憑證。以下為 `InvalidConfig`：種類不是 Corgi、沒有 `CredentialRef` 或 `Runtime.Credentials`、專案或別名為 `.`、`..` 或含 `/`、`\`，以及外部識別碼不符合 `[A-Za-z0-9_.-]{1,128}`。其餘沿用 `Source.Validate` 的分類。
- 所有請求都送往 `Endpoint` 下的 `/v1`，保留部署前綴，套用共用連線政策，不跟隨重新導向。設定 `APIKeyHeader` 時憑證只放該標頭，不送 `Authorization`。
- 每次公開操作開始時取得一次憑證，整次操作都用同一份，下次操作重新取得。取不到為 `AuthenticationFailed`，零連線，優先於請求內容的錯誤。
- 唯讀請求各自套用共用重試，探索、子專案查詢與名片採 `Discover` 期限，公鑰採 `Query` 期限。建立子專案採 `Send` 期限。
- HTTP 錯誤依共用分類，保留狀態碼與以秒表示的 `Retry-After`。problem `type` 以 `https://corgi.internal/errors/` 開頭時，`SourceCode` 為其後的代碼。404 為 `InvalidRequest`。完整收到但格式不符為 `InvalidResponse`，不重試。本文中斷為 `Unavailable`，可重試。
- 錯誤訊息與觀測不含憑證、網址、子專案名稱、外部識別碼或來源錯誤本文。

### 實際專案

- 設定 `ProjectID` 時直接使用，須為正式識別碼。以 Slug 設定時，名片網址不會相符，`Resolve` 為 `EndpointDenied`。
- 設定母專案與外部識別碼時，每次操作先在母專案下查找，再以查得的正式識別碼操作。不改用母專案。
- 找不到子專案時，`Discover` 與 `Resolve` 為 `InvalidRequest`，代碼 `subproject_not_found`。狀態為 `ARCHIVED` 或 `SUSPENDED` 時為 `Unavailable`，代碼 `subproject_archived` 或 `subproject_suspended`。這些情況都不查詢目錄或名片。其他狀態由發布別名決定能否使用。

### 子專案

- 查找時以 `externalProjectId` 篩選，跟隨 `nextCursor` 讀完所有頁。游標重複或超過 100 頁為 `InvalidResponse`。回傳的項目須逐一核對。母專案不符或缺少為 `EndpointDenied`。外部識別碼不符、缺少識別碼、識別碼不能放入路徑或與母專案相同，或同一外部識別碼對應多個不同的子專案，為 `InvalidResponse`。任何一項失敗都不建立。
- `FindSubproject` 找到即回傳，含封存與停用的子專案。`FindSubproject` 與 `EnsureSubproject` 用於設定 `ProjectID` 的來源時為 `InvalidRequest`，零連線。
- `EnsureSubproject` 的名稱去除空白後不得為空，須為有效 UTF-8，且不超過 256 位元組。冪等鍵為 1 至 255 個可見 ASCII 字元，不含空白。不符為 `InvalidRequest`，零連線。
- 已存在時沿用，不送建立請求，名稱不同也不改名。已封存時回傳該子專案，並回報 `InvalidRequest` 與代碼 `subproject_archived`。停用的子專案照常回傳，不附錯誤。
- 確認不存在才以原鍵、外部識別碼與名稱送出一次建立請求，一次呼叫至多一次。查找失敗時不建立。201 或 200 的回覆須通過相同核對，封存的處理也相同。
- 下列情況建立結果不明：連線後中斷、逾時、408、5xx（501 除外）、無法解析或核對未通過的 2xx。此時再查找一次。409 也再查找一次，因為其他程序可能已先建立。查到即視為成功，不附錯誤。
- 結果不明且查無或查找失敗時，回報原分類並符合 `UnknownOutcome`，不再建立。409 且查無或查找失敗時，回報 `InvalidRequest` 與狀態碼 409，不附 `UnknownOutcome`。其他憑證建立的子專案可能查不到。
- 其餘 4xx 與 501 為明確拒絕，連線前失敗為未送出，兩者都不再查找，也不附 `UnknownOutcome`。3xx 為 `EndpointDenied` 並符合 `UnknownOutcome`，不再查找。
- 送出後呼叫端取消或期限已到，回傳原因並符合 `UnknownOutcome`，不再查找。

### 探索

- `Discover` 讀完所有頁，頁數規則同上。別名空白或重複、內容缺少 `items`，為 `InvalidResponse`。沒有目標時 `Agents` 為空，不是錯誤。不核對名片或目的地，回傳內容為獨立副本。
- 業務契約須為 JSON 物件、布林值或 null，否則為 `InvalidResponse`。null 或未提供時 `InputSchema` 為 nil，其餘保留原文。不認得的欄位、種類與狀態照常接受。
- 單頁且附 ETag 的目錄可快取。下次以同一憑證查詢同一專案時帶 `If-None-Match`，304 沿用快取。憑證或專案不同時不帶條件，也不使用先前內容。沒有條件卻收到 304 為 `InvalidResponse`。多頁目錄不快取，每個 `Client` 只保留最近一份。
- 任何錯誤都不以快取內容代替，因此撤權後無法讀到舊目錄。

### 可接新工作的目標

- `Resolve` 依序查詢單一別名、取得公鑰、取得名片。每次都重新核對，不使用目錄快取。
- 別名須與設定相同，否則為 `InvalidResponse`。狀態為 `paused` 時為 `Unavailable`，代碼 `agent_paused`。其他非 `available` 的狀態為 `Unavailable`，代碼 `agent_status_unknown`。兩者都不取公鑰與名片，也不重試。
- `cardUrl` 須等於 `{Endpoint}/v1/projects/{正式專案}/agents/{別名}/.well-known/agent-card.json`，不符為 `EndpointDenied`，不取名片。除 `Endpoint` 結尾斜線外逐字比對。
- 名片以 Gateway 的公鑰驗證，沒有公鑰、缺少簽章或驗證失敗為 `VerificationFailed`，不重試。不採用名片的 `jku`。
- 名片須有 HTTP+JSON、協定版本 1.0 的介面，網址等於上述路徑中名片位置之前的部分加 `/http/v1`。沒有相同網址為 `EndpointDenied`，有相同網址但繫結或版本不符為 `UnsupportedCapability`。其他介面一律不採用。
- 名片將 receipt/v1、resources/v1、recovery/v1 以外的擴充列為必要時，為 `UnsupportedCapability`。回條政策為預設或 `required` 時，名片須宣告 receipt/v1，否則同樣為 `UnsupportedCapability`。
- `Card.Recovery` 只在 recovery/v1 的參數 `lookupByMessageId` 為 true 且 `retention` 為 `taskLifetime` 時為 true。`InputModes` 含預設與各技能的類型，不重複。
- `Target` 的種類為 Corgi、協定為 `A2AHTTPJSON`，`Endpoint` 為名片介面網址，`Gateway` 為來源的 `Endpoint` 原值，另含正式專案與別名。`Tenant` 與 `AgentID` 為空。
- 失敗時回傳空白結果。目標暫停不影響已有任務，見[受管任務](#受管任務)。

### 連線檢查與觀測

- `CheckConnection` 對既有專案讀取目錄，對子專案設定只在母專案下查找。不取公鑰或名片，不建立子專案。子專案尚未建立、已封存或停用都不視為錯誤。
- 觀測規則同 [觀測](observability.md#何時觀測)。操作名稱為 `check_connection`、`discover`、`resolve`、`find_subproject`、`ensure_subproject`。`RequestID`、`TaskID`、`Status`、`Verification` 為空值，用量未知。建立後的再次查找不計入 `Retries`，查找中的重試仍要計。`New` 不觀測。

## 受管任務

### 共同規則

- 任務操作先在本機核對請求或紀錄。不符時零連線，不取憑證。
- 每次公開操作取得一次憑證。`Wait` 每次查件重新取得。串流結束後的查件與驗證也重新取得，因此長時間等待期間輪替的憑證會生效。
- A2A 錯誤本文有具名原因時，分類與 `SourceCode` 同[直連 Agent](agent.md#送件)。其他錯誤採用 problem `type`。
- `Send`、`Stream`、`Cancel` 至多送出一次。其餘皆為唯讀，可依共用規則重試。
- 錯誤訊息與觀測不含內容、憑證、網址或來源錯誤本文。

### 送件

- 請求核對同[直連 Agent](agent.md)，另有兩項：`MessageID` 含 NUL 字元為 `InvalidRequest`。`Metadata` 非空為 `UnsupportedCapability`，因為 Gateway 不會轉交訊息的中繼資料。兩者皆為 `not_sent`。
- 每次送件都先執行 `Resolve` 的完整核對，失敗即為 `not_sent`，錯誤相同，`Task` 為 nil。
- 附件類型須符合名片的 `InputModes`。名片列出 `application/octet-stream` 時接受任何類型，沒有列出任何類型時不判斷。不符為 `UnsupportedCapability`。
- 片段順序同[直連 Agent](agent.md)，要求 `returnImmediately`。只有一個 JSON 或文字片段時，Gateway 以它作為任務輸入，文字為 `{"text": …}`。有多個片段時為 `{"parts": […]}`。目標設有業務契約時，消費端應將指示放入 JSON，不使用 `Instruction`。
- 送件結果的分類同[直連 Agent](agent.md)。同一 `MessageID` 內容不同時為 `rejected`、`InvalidRequest`。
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
- `Text`、`Data` 與 `Metadata` 規則同[直連 Agent](agent.md)，數值保留原文。全部成果只有一個片段且為 JSON 時，`RawOutput` 為該片段的原始位元組，可搭配 `Receipt` 離線重驗。其他情況為 `artifacts` 陣列原文。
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

- `Verification.Receipt` 與整體的狀態及原因相同。`Schema` 由 [結構驗證](runner.md#結構驗證) 驗證。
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

- `Wait` 的間隔、停止條件與錯誤同[直連 Agent](agent.md)。回條只在結束後驗證一次。
- `Cancel` 同[直連 Agent](agent.md)。回覆不作為停止證據。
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

- 規則同[直連 Agent](agent.md) 的事件與中斷恢復，另依[送件](#送件)規則核對。名片未宣告 `streaming`，為 `UnsupportedCapability`、`not_sent`。
- 使用官方 SDK 的 `StreamMessage`、`SubscribeToTask` 與 `NextRaw`。`Raw` 為事件的原文，多行 `data` 以換行合併。
- 串流只交付事件。任務結束後查件一次，以其結果作為回傳內容，因此回條、用量、停止證據與原始成果都與 `Get` 相同。查件失敗的處理同「完成後的成果」，其他結束狀態亦同。
- 停在需要輸入或授權、中途中斷，或回呼失敗時，不查件，規則同[直連 Agent](agent.md)。最後一筆事件的回呼失敗亦同，紀錄已含任務識別碼，可再查件。
- 收到立即訊息事件而尚無任務時，為 `InvalidResponse` 與 `UnknownOutcome`。
- 未以空行結束的最後一筆事件不採用。

### 受管任務的觀測

- 操作名稱為 `send`、`stream`、`subscribe`、`get`、`check_status`、`wait`、`cancel`、`confirm_stop`、`recover`。每次公開操作觀測一次，內含的 `Resolve`、查件與取公鑰不另計。
- `check_status` 與 `confirm_stop` 只帶任務狀態，不帶用量與驗證結果。
- 同一任務可能多次回報相同用量，由消費端以任務識別碼去重。
