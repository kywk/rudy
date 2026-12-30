# 設計

本頁定義共用機制，各管道的完整行為在下表的文件。搭配[產品規格](../requirements/spec.md)即可重新實作。公開簽章以 [api.txt](../../tests/api/api.txt) 為準，保存格式以 [JSON 樣本](../../tests/api/testdata)為準。文件與測試不一致時，先查清原因再改，不以其中一方直接覆蓋另一方。

| 主題 | 內容 |
| --- | --- |
| [直連模型](design/model.md) | 兩種協定的轉換、終止判斷、串流重組 |
| [直連 Agent](design/agent.md) | 名片、送件、查件、取消、SSE、有歧義的 JSON |
| [Corgi](design/corgi.md) | 子專案、探索、目標核對、回條、停止證據、查回 |
| [統一執行](design/runner.md) | `Run` 的順序、補查成果、結構與業務契約驗證、來源管理 |
| [觀測](design/observability.md) | 觀測時機、欄位、slog 與 OpenTelemetry 名稱 |
| [模擬服務](design/rudytest.md) | `rudytest` 的行為與故障案例 |
| [批次升級工具](design/upgrade.md) | `rudy-upgrade` 的設定、隔離、順序與報告 |

## 套件與依賴方向

箭頭表示引用。根套件不引用管道，管道不引用 `runner`，正式套件不引用 `rudytest`。

```mermaid
flowchart LR
    runner --> model & agent & corgi
    model --> openai["internal/openai"]
    agent --> a2a["internal/a2a"]
    corgi --> a2a
    corgi --> sdk["Corgi 官方 SDK"]
    model & agent & corgi --> shared["internal/transport、retry、telemetry"]
    root["根套件 rudy"] --> policy["internal/transport/policy"]
    root --> validation["internal/validation"]
    shared --> root
```

| 套件 | 責任 | 邊界 |
| --- | --- | --- |
| 根套件 | 契約型別、`Validate`、`VerifyOutput`、憑證解析器 | 不連線，不引用任何 SDK |
| `internal/transport` | 綁定單一來源的 `http.Client`，處理目的地、憑證、TLS、代理與回應上限 | 不重試，不判讀協定 |
| `internal/transport/policy` | 網址、位址與標頭的核准規則 | 不引用根套件，供 `Validate` 與連線共用 |
| `internal/retry` | 期限、重試、閒置計時、輪詢、錯誤分類與去敏 | 不判斷是否已送出，由協定層提供證據 |
| `internal/openai`、`internal/a2a` | 編碼、解碼與串流重組 | SDK 型別不外流。`openai` 不引用 A2A |
| `internal/telemetry` | 每次公開操作的觀測與重試計數 | 不接觸內容與錯誤訊息 |
| `internal/validation` | JSON Schema 編譯與核對 | 不讀檔、不連線 |

## 連線

每個用戶端只服務一個來源，換來源須重建。每次請求依序執行：

1. 請求的 scheme、host 須與 `Endpoint` 相同，不含使用者資訊，不可為 CONNECT。HTTP 端點另要求路徑在核准的基底路徑內，且不含 `%` 與 `\`。
2. 開始連線期限（預設 10 秒），涵蓋 DNS、憑證解析、TCP、代理 CONNECT 與 TLS。
3. 解析來源位址，或採用 `PinnedAddress`。任何一個位址未核准即為 `EndpointDenied`。代理的位址以同樣方式核對。
4. 取得憑證。未核准的來源不會走到這一步。空白或含控制字元的憑證為 `AuthenticationFailed`。
5. 依解析順序逐一嘗試 TCP 連線，剩餘時間平分給尚未嘗試的位址。這一步還沒有送出任何內容，因此不算重送。使用代理時，CONNECT 只使用來源的第一個位址。
6. 使用一次性的 HTTP/1.1 連線送出。停用連線重用與 `GetBody`，避免標準函式庫自動重送。
7. 301、302、303、307、308 為 `EndpointDenied`，不跟隨。

- **位址**　`localhost` 只能解析到本機。私有與回送位址的 HTTPS 須列入 `Allowlist`，HTTP 須逐端點列入 `PrivateHTTPEndpoints`。公開位址只允許 HTTPS。連結本地、多播、CGNAT、雲端中繼資料、文件範例與轉換用網段一律拒絕，完整清單見 [policy.go](../../internal/transport/policy/policy.go)。
- **標頭**　`Network.Headers` 不可包含逐跳、轉送、`Host`、`Cookie`、`User-Agent`、冪等鍵，或名稱含 `auth`、`token`、`key`、`secret`、`password`、`cookie` 的標頭。
- **TLS**　最低 TLS 1.2，一律核對來源主機名稱。用戶端憑證只交給來源，不交給代理。
- **回應上限**　以解壓後的位元組計算，預設 32 MiB。請求要求串流，且回應為 2xx 的 `text/event-stream` 時為 256 MiB，以整條串流計算。剛好等於上限仍為完整回應。

## 期限、重試與輪詢

| 操作 | 期限來源（預設） | 重試 |
| --- | --- | --- |
| 探索、名片、子專案查找 | `Discover`（30 秒） | 可 |
| 查件、公鑰 | `Query`（30 秒） | 可 |
| 推論、試跑 | `Inference`（120 秒） | 否 |
| 送件、建立子專案、取消 | `Send`（30 秒） | 否 |
| 串流閒置 | `StreamIdle`（60 秒） | 不適用 |
| 等待任務 | `Wait`（沿用呼叫端期限） | 不適用 |

- **重試**　只處理 `Timeout`、`Unavailable`、`RateLimited`，且結果不含 `UnknownOutcome`。預設額外兩次。第 n 次重試前等待 `100ms × 2^(n-1)` 加上同等範圍內的隨機值，並不短於 `Retry-After`。等待會超過期限時直接回傳原錯誤。期限涵蓋所有嘗試與退避。
- **輪詢**　立即查一次，之後間隔由 250 毫秒倍增至 10 秒。每次查件各自套用重試。
- **閒置**　只在等待來源時計時，任何位元組都算活動，呼叫端處理事件的時間不計。

## 狀態與錯誤

送出後的結果依證據判定，不從錯誤類型推測：

| 證據 | 狀態 | 錯誤 |
| --- | --- | --- |
| 沒有取得連線 | `not_sent` | 原分類 |
| 4xx（408 除外）或 501 | `rejected` | 依狀態碼 |
| 其他狀態碼、中斷、逾時、取消，或無法解析的 2xx | `unknown` | 原分類，並符合 `UnknownOutcome` |

HTTP 狀態碼的分類：401 `AuthenticationFailed`，403 `PermissionDenied`，402 或額度代碼 `QuotaExceeded`，408 與 504 `Timeout`，429 `RateLimited`，501 `UnsupportedCapability`，500、502、503 `Unavailable`，其餘 4xx `InvalidRequest`，其他為 `InvalidResponse`。憑證與 TLS 驗證失敗為 `InvalidConfig`。

- **去敏**　錯誤只保留分類、狀態碼、追蹤識別碼、來源代碼與等待時間，不保留 SDK 錯誤鏈、網址或本文。來源代碼與追蹤識別碼須為 128 字元內的識別字，疑似金鑰（`sk-`、`eyJ` 開頭）時捨棄。
- **設定錯誤**　`Validate` 與各套件的 `New` 回傳 `*rudy.Error`，`Reason` 以固定的英文文字指出欄位，不含設定值。`Error()` 只含分類。
- **已受理的任務**　查件或等待失敗時保留紀錄的狀態與識別碼，不含 `UnknownOutcome`。

## 效能要求

- 串流重組與 SSE 切行的成本須與資料量成正比。基準測試為 `internal/openai` 的 `BenchmarkStreamAssembly` 與 `internal/a2a` 的 `BenchmarkSplitLongLine`。
- 每次請求都建立新連線，是避免隱式重送的刻意取捨，不以連線重用改善延遲。
- Schema 每次呼叫重新編譯，成本約 0.1 毫秒，相對於遠端呼叫可忽略，因此不快取。

## 重新實作的順序

每一步通過對應測試後再往下：

1. 根套件型別與 `Validate`，以 `tests/api` 核對介面與格式。
2. `policy`、`transport`、`retry`、`telemetry`，以各套件的測試核對。
3. `rudytest`，再依序完成 `model`、`agent`、`corgi`，以 `tests/model`、`tests/agent`、`tests/corgi` 核對。
4. `runner` 與 `observe`，以 `tests/runner`、`tests/observe`、`tests/candidate` 核對。
5. `rudy-upgrade`，以 `tests/upgrade` 核對。

最後依[驗證規範](../../.agent-rules/verification.md)與[驗收矩陣](../requirements/acceptance.md)驗收。
