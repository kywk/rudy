# RU-02 工具鏈與第三方相依

2026-12-23，Go 平台。以 Rudy `ecd0a8f43d8795b2530ee87b26ef0c2a678a7943` 為升級基準，沿用 [RU-01 隔離方式](baseline.md)。依 Q36 將最低版本定為 `go 1.26.0`，在 macOS arm64 以 Go 1.26.12 與 1.27.4 驗證同一個消費端模組。未單獨執行 1.26.0。

## 相容性判斷

| 候選與版本 | 宣告 Go | 1.26.12 | 1.27.4 | 交接決策 |
| --- | --- | --- | --- | --- |
| `github.com/openai/openai-go/v3` v3.111.0 | 1.26.0 | 通過 | 通過 | RU-08、09 採官方 SDK 的兩個 service，顯式注入傳輸並停用重試 |
| `github.com/a2aproject/a2a-go/v2` v2.9.0 | 1.26.0 | 通過 | 通過 | RU-10 採官方 SDK 的 HTTP+JSON 與 JSON-RPC，逐一核准傳輸與目的地。Corgi 專屬通訊仍使用官方 Corgi SDK |
| `github.com/santhosh-tekuri/jsonschema/v6` v6.0.3 | 1.21 | 通過 | 通過 | RU-16 交由此套件驗證結構，業務核對留在消費端 |
| `go.opentelemetry.io/otel/trace` v1.48.0 | 1.26.0 | 通過 | 通過 | RU-17 選用追蹤介面，核心保留可停用的觀測介面，無須預設安裝匯出器 |

A01 的四項候選已在同一份[相依清單](https://github.com/kywk/rudy/blob/v0.2.0/tests/p0/toolchain/testdata/consumer.mod)與[h1 校驗碼](https://github.com/kywk/rudy/blob/v0.2.0/tests/p0/toolchain/testdata/consumer.sum)共同驗證。由 Go 1.26.12 執行 `go mod tidy` 解析，含共用的 `golang.org/x/text` v0.43.0。各管道實作時再將實際使用的版本加入根模組。低於 Go 1.26 的建置環境須先升級才能導入 Rudy。

## 合成探針結果

- **A05、A07 模型**　[模型探針](https://github.com/kywk/rudy/blob/v0.2.0/tests/p0/toolchain/testdata/core_test.go)注入自訂 `http.Client`。Chat Completions 持續回 429 時預設共送 3 次。加上 `option.WithMaxRetries(0)` 後只送 1 次，Responses 的 503 也只送 1 次。用 `openai.NewChatCompletionService` 與 `responses.NewResponseService` 避免 `NewClient` 自動載入環境憑證與標頭。兩條路徑各保留單一 `/deploy/v1/` 前綴，取得文字、用量與本例逐位元組相符的 `RawJSON()`。
- **A05、A09 外部 Agent**　[繫結探針](https://github.com/kywk/rudy/blob/v0.2.0/tests/p0/toolchain/testdata/a2a_test.go)驗證協定版本 1.0，關閉預設傳輸，分別以 `WithRESTTransport`、`WithJSONRPCTransport` 注入替身。HTTP+JSON 與 JSON-RPC 均辨識立即訊息及任務，503 各送 1 次。兩者把 `{"z":1.00, "a":2}` 解析成資料後再用 JSON 編碼都得到 `{"a":2,"z":1}`。須在轉型前保留待核對的成果原件，不可從解析後的物件重建。
- **串流中斷**　[傳輸替身](https://github.com/kywk/rudy/blob/v0.2.0/tests/p0/toolchain/testdata/transport_test.go)在一個 SSE 事件後注入 `io.ErrUnexpectedEOF`。兩種模型 API 均先讀到文字片段再取得錯誤。兩種 Agent 繫結均先取得任務編號再取得錯誤。每案各送 1 次，後續處置依原任務查件。
- **結構與觀測**　記憶體內 Schema 接受含必填欄位的物件並拒絕缺欄物件。OpenTelemetry noop tracer 保留父層的 SpanContext，未啟用記錄。

## 重播

在隔離的 Rudy 工作樹執行。升級批號為 `go126-1223`，重播時換新批號。下例的執行檔路徑依本機安裝位置調整。首次須從 Go 模組來源取得相依。模型與 Agent 請求全部由記憶體替身處理。

```sh
low="$HOME/go/pkg/mod/golang.org/toolchain@v0.0.1-go1.26.12.darwin-arm64/bin/go"
main="$HOME/.local/share/mise/installs/go/1.27.4/bin/go"
bash scripts/isolated.sh RU-02 replay-01 bash tests/p0/toolchain/run.sh "$low" "$main"
```

[執行腳本](https://github.com/kywk/rudy/blob/v0.2.0/tests/p0/toolchain/run.sh)以 `GOTOOLCHAIN=local`、`GOWORK=off` 核對兩個執行檔的 `go env GOVERSION` 分別屬於 1.26 與 1.27 系列。在 `RUDY_TEST_ROOT` 內建立一份臨時模組，再以兩套工具鏈各執行一次 `go test -mod=readonly -v ./...`。工作樹與暫存資料由 PM 合流後統一清理。

本次只驗證選型。尚未驗證 Rudy 的端點授權、唯讀退避與整體期限、名片驗證、工具片段重組、無錯誤 EOF 缺少終態、完整 Schema 方言或實際觀測匯出。這些結果不代表 A01、A05、A07、A09 的候選版整體通過。
