# 連線與執行規則

任務狀態、結果驗證及用量的語意見[消費端呼叫契約](consumer-contract.md)。

## 連線目的地

消費端可依主機名稱、IP 位址或 CIDR 網段設定允許清單。Rudy 在實際建立連線時核對目的地。來源設定、探索結果與 Agent 名片都不能自行放寬連線政策。

| 目的地 | 預設行為 |
| --- | --- |
| 公開 HTTPS | 允許連至已設定的端點 |
| 私有網路 HTTPS | 只允許明確核准的目的地 |
| 私有網路 HTTP | 只允許明確核准使用 HTTP 的內網端點 |
| 本機端點，例如 localhost | 須明確核准。`localhost` 解析到非本機位址時拒絕 |
| HTTP 重新導向 | 不自動跟隨，即使目的地在允許清單內 |
| 雲端執行個體中繼資料服務等特殊位址 | 拒絕連線 |

例如，已設定的公開主機名稱若在連線時解析到內網位址，仍須通過內網核准規則。核准某個內網網段，不會解除對特殊位址的限制。

### 企業網路設定

Rudy 預設驗證 TLS 憑證。消費端可按部署需求設定自訂 CA、mTLS 用戶端憑證、HTTP 或 HTTPS 代理伺服器、自訂 HTTP 標頭與企業 API Key 標頭，亦可注入 Go Transport。使用代理伺服器或自訂傳輸時，仍須遵守目的地限制與憑證保護規則。

### 傳輸設定

建立用戶端時只檢查設定，發出請求時才解析目的地及代理。所有 DNS 回覆均須符合政策，實際撥號或代理的 CONNECT 使用已核對的數字位址，TLS 仍核對原主機名。主機有多個位址時，依序嘗試建立連線，連上後才送出請求。換來源時重建用戶端。

- `Network.Allowlist` 接受主機名稱、IP 或 CIDR。對內網 HTTP，另用 `PrivateHTTPEndpoints` 逐一列出完整端點，核准範圍含該基底路徑下的請求。代理也要核准，且須支援 CONNECT。
- `Network.PinnedAddress` 指定來源主機唯一可連線的 IP，設定後不查來源的 DNS，TLS 仍核對原主機名稱。HTTPS 的內網 IP 仍須列入 `Allowlist`，已核准的 `PrivateHTTPEndpoints` 不必重複列出，禁用的位址仍會拒絕。端點本身是 IP 時兩者須相同。使用代理時，CONNECT 的目的地是這個 IP，代理的位址另行解析。
- `Runtime.RootCAs` 與 `Runtime.ClientCertificate` 用於 TLS。只向來源提供用戶端憑證。非機密標頭放在 `Network.Headers`，預設使用 Bearer 認證，企業金鑰可指定 `APIKeyHeader`。
- `Runtime.Transport` 限用 `*http.Transport` 作為設定範本。採用壓縮開關、讀寫緩衝區、回應標頭大小與逾時、Expect-Continue 等待設定。撥號、代理和 TLS 由 Rudy 控制。
- `Network.MaxResponseBytes` 限制單次回應本文解壓後的大小，事件串流以整條串流計算。不填時一般回應為 32 MiB，事件串流為 256 MiB，`-1` 不限制。串流請求收到錯誤或 `Content-Type` 不是 `text/event-stream` 的回應時，採一般回應的上限。超過時停止讀取並回報 `InvalidResponse`。推論與送件的結果仍為不明，不重送。查詢不重試。A2A 與 Corgi 的事件串流超過時視為中斷，回報 `Unavailable`，已受理的任務可改用查件接續。
- 現階段拒絕重新導向。為避免底層透明重送，每次請求使用獨立的 HTTP/1.1 連線。這會增加新連線與 TLS 握手成本。

## 逾時與期限

| 計時範圍 | 預設值 |
| --- | --- |
| 建立連線 | 10 秒 |
| 探索及單次查件 | 30 秒 |
| 模型單次推論 | 120 秒 |
| Agent 送件 | 30 秒 |
| 串流閒置 | 60 秒 |
| 等待任務完成 | 由消費端指定期限 |

消費端可覆寫各項設定。呼叫端的 `context` 期限更早時，以較早的期限為準。網路請求逾時、本機等待期限及遠端任務執行期限分開計算。

例如，Agent 在 5 秒內回傳任務編號，執行工作需要 20 分鐘。送件已完成，30 秒的送件逾時不會在第 30 秒取消工作。若消費端只願等待 2 分鐘，到期後可保留任務紀錄，稍後再查件。

## 自動重試

重試資格由操作的效果決定。一次正常查件得到「執行中」後，稍後再查屬於追蹤進度。只有本次查詢發生暫時性錯誤而再次發出同一查詢時，才計入重試次數。

| 操作或情況 | 處理原則 |
| --- | --- |
| Agent 探索、任務狀態查詢、公開金鑰取得 | 暫時性錯誤可有限重試 |
| 模型推論、Agent 送件 | 不自動重送，包含模型試跑 |
| 建立子專案 | 回應遺失時先[查回建案結果](corgi-integration.md)，不直接再建 |
| 取消任務 | 回應遺失時先查原任務狀態，不直接再送取消 |
| 驗證失敗、身分驗證失敗、授權遭拒 | 不自動重試 |

符合條件的唯讀操作，預設最多額外重試兩次，連同首次請求共三次。重試採指數退避並加入隨機延遲，遵守 `Retry-After` 與呼叫的整體期限。若剩餘時間不足以等到允許重試的時點，就停止重試。消費端可調整重試次數或完全停用。

### 期限與重試的設定

消費端只需設定來源的 `Timeouts` 和 `MaxReadRetries`，並以 `context` 控制整體期限。各管道自行套用期限、重試與閒置計時，底層 SDK 內建的重試已關閉。

## 錯誤分類

Rudy 提供可用 Go `errors.Is` 判斷的錯誤類別。來源有提供時，保留 HTTP 狀態碼、來源錯誤代碼、追蹤識別碼與建議等待時間，讓消費端無須解析錯誤訊息。

用 `errors.As` 取得 `*rudy.Error` 讀取上述資訊。設定錯誤的 `Reason` 指出不符的欄位，例如 `Endpoint is not approved by Network`，不含設定值。文字供人閱讀，可能調整，程式不可比對。追蹤識別碼取自回應的 `X-Request-Id`。JSON-RPC 沒有提供原因名稱時，來源代碼採標準錯誤碼對應的名稱，例如 `-32000` 為 `SERVER_ERROR`。本機拒絕沒有狀態碼與來源代碼。

| 類別 | 意義 |
| --- | --- |
| `InvalidConfig` | 來源設定錯誤 |
| `InvalidRequest` | 請求內容錯誤 |
| `AuthenticationFailed` | 身分驗證失敗 |
| `PermissionDenied` | 權限不足 |
| `EndpointDenied` | 目的地未核准 |
| `UnsupportedCapability` | 來源不支援必要能力 |
| `RateLimited` | 超過呼叫速率 |
| `QuotaExceeded` | 額度不足 |
| `Timeout` | 本次操作逾時 |
| `Unavailable` | 服務不可用 |
| `InvalidResponse` | 回應格式錯誤，含 A2A 協定欄位重複（不分大小寫）與立即回覆的角色不是 `ROLE_AGENT` |
| `VerificationFailed` | 結果驗證失敗 |
| `UnknownOutcome` | 無法確認是否受理或執行結果 |

錯誤描述本次操作遇到的問題。判斷是否已經執行，仍須查看任務狀態與紀錄。

- 使用 `errors.Is` 判斷類別，不要用 `==` 或比對文字。結果不明時會同時包含原因與 `UnknownOutcome`。
- `Timeout` 同時符合 `context.DeadlineExceeded`。送出前由呼叫端取消時，只回傳 `context.Canceled`。

| 情境 | 可確認的事實與下一步 |
| --- | --- |
| 送件後逾時，尚未取得任務編號 | 受理情況為 `unknown`。來源支援時依原訊息識別碼查回，禁止自動重送 |
| 已受理的任務查件逾時 | 保留任務編號及受理紀錄，依唯讀重試規則查件 |
| 任務已完成，執行回條驗證失敗 | 保留 `completed`，另報 `VerificationFailed`，不重新派工 |

## 日誌、指標與追蹤

消費端可透過共用 Observer 介面選用 Go `slog`、OpenTelemetry 追蹤與指標、自訂觀測器，或停用觀測。核心函式庫不強制依賴監控平台，也不自行啟動監控伺服器。

將觀測器設在 `Source.Runtime.Observer`，再建立管道用戶端。每次 `Run` 記一筆，內部送件、等待與查件不重複計算，重試次數累計在同一筆。回呼另行發起的操作獨立記錄。模型的本機能力查詢與不支援的試跑不產生觀測。用法見[觀測範例](../examples/observe/observe.go)，欄位與屬性名稱見[觀測設計](architecture/design/observability.md)。

| 方式 | 設定 |
| --- | --- |
| slog | [`observe.Slog(logger)`](../observe/observe.go) |
| OpenTelemetry | [`otelobserve.New(traces, metrics)`](../observe/otelobserve/otelobserve.go)，提供者與匯出器由消費端管理，傳入 nil 即停用該項 |
| 自訂 | 實作 `rudy.Observer`。以 `observe.Multi` 合併多個 |
| 停用 | 不設定 `Observer` |

觀測器在操作回傳前同步執行，需自行避免長時間阻塞，並支援並行呼叫。

啟用診斷時，預設採以下記錄範圍。

| 預設可記錄 | 預設排除 |
| --- | --- |
| 請求與任務識別碼、管道、操作類型 | API Key、認證標頭及憑證內容 |
| 耗時、狀態、錯誤分類 | 提示詞、輸入與輸出全文 |
| Token 用量與成本 | 附件內容、原始 HTTP 請求與回應本文 |

消費端可按來源彙整呼叫次數與成功率，分別觀察連線、推論及任務執行耗時，並追蹤用量、成本、限流、重試、錯誤分布、結果不明、取消及驗證失敗。未回報的用量與成本保留未知。

診斷資料不得經由錯誤訊息帶出已排除的內容。若業務需要留存原件，由消費端在取得明確授權後另行處理。
