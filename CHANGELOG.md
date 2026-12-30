# 變更紀錄

版本依[語意化版本](docs/release.md#版本與交付)編號。`v0.x` 可能調整公開介面，每版列出升級步驟。

## 未發布

公開介面、JSON 格式與最低 Go 1.26.0 不變。`v1.0.0-rc.1` 的內容已固定，這些變更須另立候選版。

### 改善

- 長串流的耗時與記憶體改為與長度成正比。5 萬段文字的重組由約 1.1 秒、配置 10 GB 降為約 30 毫秒、18 MB。分多次收到的 16 MiB A2A 事件，切行由約 2 秒降為約 7 毫秒。
- 設定錯誤可用 `errors.As` 取得 `*rudy.Error`，`Reason` 指出不符的欄位，不含設定值。`errors.Is` 與 `Error()` 的結果不變。
- 主機有多個位址時依序嘗試建立連線，先前只使用第一個。所有位址仍須通過目的地政策，連上後才送出請求。
- `rudy-upgrade` 加入 `help`，執行時顯示進度，並在終端列出各案未通過的原因。

### 相依

- 建議工具鏈改為 Go 1.27.5。間接相依更新至最新版：`coder/websocket` v1.8.17、`tidwall/gjson` v1.22.3、`tidwall/match` v1.2.3、`tidwall/pretty` v1.4.0、`tidwall/sjson` v1.2.12、`golang.org/x/mod` v0.44.0、`golang.org/x/sys` v0.51.0、`golang.org/x/text` v0.45.0。

## v1.0.0-rc.1（2026-12-25，發布候選版）

以 `v0.2.0` 的八個公開套件、錯誤代碼及 JSON 樣本為[相容基準](docs/release.md#相容範圍)。產品程式與相依未變。封裝預演與發布後檢查支援 RC 標籤。

- 最低 Go 1.26.0，建議 1.26.12。維持 Chat Completions、Responses、A2A 1.0（HTTP+JSON、JSON-RPC）與 Corgi Go SDK v0.1.0。
- 執行 `go get github.com/kywk/rudy@v1.0.0-rc.1`、`go mod tidy`，核對實際 SDK 版本並重跑產品回歸。從 `v0.2.0` 升級無須改程式或轉換紀錄，從更早版本升級先依下節處理。
- RC 供驗收。正式版仍須獨立核准，產品自行安排部署。

## v0.2.0（2026-12-25）

`v1` 前的介面調整，並訂出預定的[相容範圍](docs/release.md#相容範圍)。Go、協定與 Corgi 的版本需求和 `v0.1.2` 相同。

### 不相容變更

- `Network.MaxResponseBytes` 不填時改為有上限：一般回應 32 MiB，事件串流 256 MiB。先前不限制。需要更大的回應時明確設定，`-1` 表示不限制。外部 Agent 與 Corgi 的事件串流超過時回報 `Unavailable`，`Run` 會改用查件取得已受理任務的結果。
- 移除 `RunOptions.RemoteDeadline`。先前沒有來源支援，填寫即被拒絕。
- `Runtime.Transport` 的型別改為 `*http.Transport`。先前可傳入其他 `http.RoundTripper`，但驗證時會被拒絕。
- 移除 `corgi` 套件的 `ReasonReceiptMissing`、`ReasonReceiptInvalid`、`ReasonReceiptPartial`、`ReasonReceiptDisabled`、`ReasonKeysUnavailable`，改用根套件的同名常數，字串不變。

### 修正

- 外部 Agent 回報完成但沒有附上成果時，`Run` 會查件一次取得成果，不重送。先前可能回報成功與空白成果，或誤報 `invalid_output`。`agent` 套件的專用介面不變。
- A2A 協定訊息的 JSON 巢狀過深時立即停止解析，避免惡意回覆占用大量記憶體。

### 升級步驟

1. 執行 `go get github.com/kywk/rudy@v0.2.0` 與 `go mod tidy`，依編譯錯誤移除或改名上述項目。
2. 確認是否會收到超過預設上限的回應，需要時設定 `Network.MaxResponseBytes`。
3. 已保存的 `TaskRecord` 可直接沿用。

## v0.1.2（2026-12-24）

補強對異常 A2A 回覆的處理。Go、協定與 Corgi 的版本需求和 `v0.1.1` 相同。

### 修正

- A2A 協定欄位重複或只有大小寫不同時（例如 `parts` 與 `PARTS`），回報 `InvalidResponse`，不再採用最後一個。適用外部 Agent 與 Corgi 的送件回覆、任務、串流事件、錯誤物件與名片。
- 立即回覆的訊息角色必須是 `ROLE_AGENT`，缺少角色或 `ROLE_USER` 為 `InvalidResponse`。先前會視為完成的成果。
- 串流的 `statusUpdate` 狀態格式錯誤但帶有任務識別碼時，保留該任務並呼叫 `OnTask`，再回報 `InvalidResponse`，與其他事件一致。先前會遺失任務識別碼。

送件後無法確認任務識別碼時，狀態為 `unknown` 並含 `UnknownOutcome`，不自動重送。識別碼明確時仍保留任務紀錄，可用 `Get` 查回。

業務資料（片段的 `data`）與 `metadata` 的內容不檢查，`id` 與 `ID` 並存時原樣交付。不接受這類內容的消費端須自行檢查。

### 相容性

升級不需要修改程式。外部 Agent 的立即回覆若沒有填寫 `ROLE_AGENT`，升級後會失敗，須請來源依 A2A 1.0 修正。Corgi 受管任務不受影響。

## v0.1.1（2026-12-24）

依第二批消費端的導入結果補強。Go、協定與 Corgi 的版本需求和 `v0.1.0` 相同。

### 新增

- 任務結果的 `Result.Metadata` 增加 `a2a.contextId` 與 `a2a.timestamp`，內容是來源原文的 JSON 字串，適用外部 Agent 與 Corgi。來源沒有提供或立即回覆訊息時沒有該鍵，也不採用遠端 metadata 的同名內容。
- `Network.PinnedAddress` 限定來源主機只連到指定的 IP，TLS 仍核對原主機名稱。
- `cmd/rudy-upgrade` 盤點並準備多個專案的 Rudy 升級，逐案產生報告與修補檔。用法見[批次升級](docs/release.md#跨專案批次升級)。

### 修正

- `Result.Metadata` 不再採用遠端 metadata 中的 `a2a.state`。先前來源沒有提供狀態或立即回覆訊息時，會保留遠端填寫的值。

升級不需要修改程式。

## v0.1.0（2026-12-24）

第一個供消費端整合的版本，以 Apache License 2.0 授權。已用真實 Corgi Gateway  驗收，範圍與限制見[整合驗收紀錄](docs/tracking/p6.md)。

### 新增

- **統一執行**　`runner.Runner` 以同一個 `Run` 呼叫模型、外部 Agent 與 Corgi，來源接受相同輸入時只需更換設定。提供連線檢查、探索與能力查詢，模型另可試跑。
- **模型**　`model` 支援 Chat Completions 與 Responses 的一般請求、串流、多輪對話、工具呼叫格式與結構化輸出，也支援只有 JSON 物件模式的端點。
- **外部 Agent**　`agent` 支援 A2A 1.0 的名片核對、送件、查件、等待、取消、串流與接續。
- **Corgi**　`corgi` 支援子專案、探索、受管任務、執行回條驗證、依訊息識別碼查回與停止查證。
- **成果驗證**　`rudy.VerifyOutput` 依 JSON Schema 核對成果。回條與結構的驗證結果和任務狀態分開回報。
- **連線**　目的地允許清單、自訂 CA、mTLS、HTTP 或 HTTPS 代理、企業金鑰標頭、回應大小上限。推論與送件不自動重送，唯讀操作有限重試。
- **觀測**　`observe` 提供 slog，`observe/otelobserve` 提供 OpenTelemetry，均為選用。
- **測試工具**　`rudytest` 提供三種來源的本機模擬服務與故障案例。

### 版本需求

| 項目 | 版本 |
| --- | --- |
| Go | 最低 1.26.0，建議 1.26.12，另驗 1.27.4 |
| 模型協定 | OpenAI 相容的 Chat Completions、Responses |
| Agent 協定 | A2A 1.0，HTTP+JSON 與 JSON-RPC |
| Corgi Go SDK | `github.com/kywk/corgi/sdks/go` v0.1.0 |
| Corgi Gateway | 須提供 v1 契約、`receipt/v1`、`usage/v1` 與暫停時查回，對應 Corgi `main` 的 `1f1e4f76` 以上。金鑰授權目標使用 `*` 時須為 `df0f1632` 以上 |

其餘直接相依見 [go.mod](go.mod)。

### 導入時要做的事

1. 將建置環境、CI 與離線建置工具升級到 Go 1.26 以上。
2. 移除指向內附或舊路徑 Corgi SDK 的 `replace` 與 Git 來源映射。正式路徑為 `github.com/kywk/corgi/sdks/go`。
3. 核准內網與本機端點，並以[憑證解析器](docs/consumer-contract.md)提供金鑰。設定檔只保存參照。
4. 送件前先保存紀錄，並保存 `OnTask` 與回傳的 `Result.Task`，重啟後以原紀錄查回。結果不明時 `OnTask` 不會被呼叫，也不可重送。詳見[保存與查回](docs/consumer-contract.md#保存與查回)。
5. 輸出上限、推理強度與費用額度在 LLM Gateway 設定。Rudy 不提供這些參數，只回報用量。
