# 直連 Agent

共用機制見[設計總覽](../design.md)，使用方式見[呼叫契約](../../consumer-contract.md#agent-任務)。

公開介面見 [client.go](../../../agent/client.go)。

## 名片與目的地

- `Source.Endpoint` 是唯一核准的 A2A 介面網址，憑證與工作只送往此處。名片取自 `CardTrust.URL`，空值採同源的 `/.well-known/agent-card.json`，須同源且符合網路政策。內網 HTTP 的名片位址也要列入 `PrivateHTTPEndpoints`，否則為 `EndpointDenied`，不連線。
- 需要名片的情況：`Protocol` 空白、設定了任何 `CardTrust` 欄位，或呼叫 `CheckConnection`、`Discover`、`Stream`。其餘 `Send` 直接使用設定的繫結，不取名片。`Send` 與 `Stream` 沿用同一 `Client` 已核對成功的名片，`Discover` 與 `CheckConnection` 每次重取。查件、等待、取消與重新訂閱依任務紀錄，不取名片。
- 取名片屬唯讀 `Discover`，套用重試。401、403 等依共用分類，404 為 `UnsupportedCapability`，無法解析為 `InvalidResponse`。
- `Digest` 以收到的原始位元組計算。`SigningKeyRef` 由 `Runtime.Credentials` 取得 PEM 公開金鑰，任一金鑰驗過任一簽章即可。摘要不符、缺少簽章或驗證失敗為 `VerificationFailed`，金鑰取不到為 `AuthenticationFailed`，內容不是可用公開金鑰為 `InvalidConfig`。不採用名片的 `jku`。
- 從名片依序選第一個符合的介面：網址與 `Endpoint` 相同（忽略結尾斜線與主機大小寫），協定版本為 1.0，繫結與 `Protocol` 相同，空白時接受兩種。沒有相同網址為 `EndpointDenied`。有相同網址但版本或繫結不符為 `UnsupportedCapability`。名片列出的其他網址一律不連線。
- 名片有必要的協定擴充時，`Send` 與 `Stream` 回 `UnsupportedCapability`。必要擴充不影響 `Discover` 與 `CheckConnection`。`Client` 有已核對的名片時，`Send` 一律套用其租戶、擴充與附件類型，之後 `Discover` 失敗不作廢該名片。名片租戶含 `.` 或 `..` 路徑段且使用 HTTP+JSON 時為 `EndpointDenied`。名片任何一項未通過時狀態均為 `not_sent`，且沒有送件請求。

## 送件

- `MessageID` 必填，原樣作為 A2A 訊息識別碼。`Instruction` 可省略，作為第一個文字片段。`Input` 的文字與 JSON 擇一，JSON 以 data 片段原文送出。附件為 raw 片段，保留檔名與類型，缺少類型或內容為無效。`Metadata` 放入訊息 metadata。無效輸入為 `InvalidRequest`、`not_sent`、零連線。
- 固定要求 `returnImmediately`，讓來源儘快交還任務編號。有 `OutputSchema` 時宣告接受 `application/json`，不傳送 Schema，結構驗證見 [結構驗證](runner.md#結構驗證)。已取得名片且其輸入類型（含各技能）非空、不含附件類型時，附件為 `UnsupportedCapability`。每次請求帶 `A2A-Version: 1.0`。
- 送件一律至多一次。連線前失敗為 `not_sent`。HTTP 4xx（408 除外）與 501 為 `rejected`。JSON-RPC 錯誤中，`-32700`、`-32600`～`-32602` 與 A2A 具名錯誤 `-32001`～`-32009`、`-31401`（未驗證）、`-31403`（無權限）為 `rejected`，其中 `-32006`（來源回覆無效）例外，為 `unknown` 與 `InvalidResponse`。`-32603`、`-32000` 及其他代碼為 `unknown` 與 `Unavailable`。3xx（不跟隨，分類為 `EndpointDenied`）、408、其餘 5xx、連線後中斷、逾時、取消及無法解析的 2xx 為 `unknown`，錯誤同時符合原分類與 `UnknownOutcome`。
- 具名錯誤分類：未驗證為 `AuthenticationFailed`，無權限為 `PermissionDenied`，不支援的操作、方法、內容類型、版本或擴充為 `UnsupportedCapability`，找不到任務、不可取消、參數或請求錯誤為 `InvalidRequest`。`SourceCode` 採 A2A 的原因代碼，例如 `TASK_NOT_FOUND`。`RetryAfter` 有提供即保留。HTTP+JSON 的錯誤本文有原因代碼時優先採用其分類，狀態仍依 HTTP 狀態碼。

## 結果與狀態

- 立即訊息為 `completed`，`Task` 為 nil。受理任務時 `Task` 固定來源 ID、版本、`RequestID`、`MessageID`、`TaskID` 與 `Target`（種類、實際繫結、`Endpoint`、`Tenant`），並與 `Status`、`TaskID` 一致。`rejected` 與 `unknown` 也附上紀錄。`not_sent` 為 nil。
- 任務狀態對應：submitted、working、input-required、auth-required 為 `accepted`，completed 為 `completed`，failed 為 `failed`，canceled 為 `cancelled`，rejected 為 `rejected`。這些由來源確認的狀態都不附錯誤。狀態缺少或無法辨識時為 `accepted` 並回 `InvalidResponse`，保留任務紀錄。`Result.Metadata` 的 `a2a.state`、`a2a.contextId`、`a2a.timestamp` 為來源對應欄位的 JSON 字串原文，由 Rudy 填寫，遠端自填的同名鍵一律移除。其餘 metadata 為來源原文。
- `Text` 為成果的文字片段依序串接，不同成果以換行分隔。沒有成果時採狀態訊息的文字。整份結果恰有一個 data 片段時，`Data` 為其原始位元組，不經重新編碼。`RawOutput` 為 `artifacts` 陣列或立即訊息 `parts` 陣列的原始位元組，沒有則為空。用量均為未知，`Verification` 各項為 `unverified`。

## 查件、等待與取消

- 使用紀錄前核對：來源 ID 不同或缺少 `TaskID`（`Recover` 除外）為 `InvalidRequest`。紀錄的種類、網址或繫結與目前來源不同為 `EndpointDenied`。來源未指定繫結時沿用紀錄的繫結。來源版本可以不同，結果保留原版本。核對失敗時零連線，不取憑證，回傳紀錄中原有的狀態。
- `Get`、`CheckStatus` 為唯讀 `Query`，套用重試，請求不要求歷史訊息。失敗時保留紀錄的狀態與識別碼，錯誤不含 `UnknownOutcome`。回覆的任務識別碼不符為 `InvalidResponse`，不採用內容。
- `Wait` 立即查一次，之後以 250 毫秒起倍增、上限 10 秒的間隔查詢。結束狀態回傳結果。input-required 與 auth-required 停止等待，保留 `accepted` 並回 `UnsupportedCapability`，`SourceCode` 為狀態原文。單次查件失敗即回傳該錯誤，由呼叫端決定是否再等。等待期限到為 `Timeout`，呼叫端取消為 `context.Canceled`，兩者都不送取消。
- `Cancel` 至多送一次，不重試。收到任務回覆時 `CancelAccepted` 為 true，狀態依來源回報。來源明確拒絕時為 false 並回錯誤，先前已為 true 則保留，狀態保留原值。結果不明時維持 nil，錯誤符合 `UnknownOutcome`，狀態保留原值，由呼叫端先查件。收到 3xx 時不跟隨，為 `EndpointDenied` 並符合 `UnknownOutcome`。期限採 `Send`。任何情況都不填 `ProcessStopped` 與 `ResourcesReleased`。
- `Recover` 有 `TaskID` 時同 `Get`。只有 `MessageID` 時回 `unknown`、`UnsupportedCapability` 與 `UnknownOutcome`，零連線。A2A 1.0 沒有依訊息識別碼查回的標準操作，不以列出全部任務代替。

## 事件與中斷恢復

- `Stream` 與 `Send` 使用相同的輸入、名片與送件規則，另要求名片宣告 `streaming`，否則為 `UnsupportedCapability`、`not_sent`、零送件。`OnTask` 與 `OnEvent` 均可為 nil。`Subscribe` 使用與查件相同的紀錄核對，不取名片，`onEvent` 可為 nil。
- 收到標頭前採 `Send` 期限，之後改採串流閒置期限，任何收到的位元組（含心跳）都算活動。`Wait` 是整體期限。串流至多開啟一次，不自動重連或重送。`Subscribe` 屬唯讀，開啟時遇到共用規則的暫時錯誤可重試，收到成功標頭後不重試。
- 事件順序同來源。任務與狀態更新為 `EventTaskStatus`，帶對應的 `Status`。成果更新為 `EventArtifact`，文字放 `TextDelta`。立即訊息為 `EventProtocol`。`ProtocolEvent` 為 `task`、`statusUpdate`、`artifactUpdate` 或 `message`。`Raw` 為事件物件的原始位元組，JSON-RPC 取 `result`。事件帶 `RequestID` 與 `TaskID`。未知事件為 `EventProtocol`，原樣交付後繼續。
- `Stream` 首次取得任務識別碼時，先呼叫 `OnTask` 一次，再呼叫該事件的 `OnEvent`。`Subscribe` 不呼叫 `OnTask`。後續事件的任務識別碼不符為 `InvalidResponse`，不交付該事件。
- 成果依 `artifactId` 彙整並維持首次出現順序。`append` 為 true 時接續片段，否則取代同一成果。任務事件帶有成果時以其取代已彙整內容。最終 `Text`、`Data` 規則同查件，`RawOutput` 為彙整後的 `artifacts`，各片段保留原始位元組。
- 任務到達結束狀態即停止讀取並回傳，不等來源關閉連線。立即訊息為 `completed`，`Task` 為 nil。input-required 與 auth-required 同 `Wait`，停止讀取並回 `UnsupportedCapability`。
- 已取得任務識別碼後中斷、提前結束或閒置，保留最後確認的狀態與任務紀錄，回 `Unavailable` 或 `Timeout`，不含 `UnknownOutcome`，由呼叫端以 `Get`、`Wait` 或 `Subscribe` 接續。尚未取得時，`Stream` 為 `unknown` 並含 `UnknownOutcome`。呼叫端取消為 `context.Canceled`，不送取消。無法解析的事件為 `InvalidResponse`，保留先前狀態。
- 回呼失敗即停止讀取，原樣回傳該錯誤與目前結果，不取消任務。`OnTask` 失敗時不再呼叫 `OnEvent`。
- 開啟串流的錯誤分類同送件（`Stream`）與查件（`Subscribe`），含 HTTP 200 內容為 JSON 的 JSON-RPC 錯誤，以及串流事件中的 JSON-RPC 錯誤。成功狀態但內容類型不是事件串流且沒有錯誤物件時為 `InvalidResponse`。
- 事件內容格式錯誤但帶有任務識別碼時，先呼叫 `OnTask` 再回 `InvalidResponse`，不交付該事件。單一事件同時含兩種內容為 `InvalidResponse`。取得任務前回呼失敗時，回傳錯誤同時符合原錯誤與 `UnknownOutcome`。
- `append` 指向未出現過的成果時視為新成果，缺少 `artifactId` 為 `InvalidResponse`。`Subscribe` 的開啟重試共用一個 `Send` 期限。

## 有歧義的 JSON

`encoding/json` 不分大小寫比對欄位並採用最後一個，因此解析前先以單次掃描核對協定欄位是否重複（不分大小寫）。Corgi 的 A2A 回覆適用相同規則。

| 重複的位置 | 處理 |
| --- | --- |
| 送件回覆外層、訊息，或任務最外層 | 整份不採用，結果為 `unknown` |
| 任務的狀態物件 | 保留任務識別碼，狀態為 `accepted` |
| 成果、狀態訊息或歷史訊息 | 保留任務識別碼與狀態，不採用重複的部分 |
| 串流事件 | 不交付該事件，保留先前確認的內容 |
| 錯誤物件 | 不採用原因代碼。成功狀態碼下維持 `unknown` |
| 依訊息識別碼查回的清單或任務最外層 | 不採用識別碼，維持 `unknown` |
| 名片 | 不採用名片，不送件 |
| `data`、`metadata` 與未知欄位的內容 | 不檢查，由消費端決定 |

- HTTP 錯誤仍依狀態碼分類，其餘一律為 `InvalidResponse`。立即訊息的角色須為 `ROLE_AGENT`，任務的過程訊息不要求角色。
- 巢狀以整個訊息計算，含 JSON-RPC 封套。超過 10000 層時停止解析，為 `InvalidResponse`。來源以 4xx 拒絕時仍依狀態碼分類。
- SSE 接受 LF、CRLF 與單獨的 CR 換行。一行分多次收到時從上次掃描的位置繼續，不重掃整個緩衝區。
