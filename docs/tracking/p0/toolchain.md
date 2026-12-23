# RU-02 工具鏈與第三方相依

2026-12-23，Go 平台，基準 [RU-01](baseline.md) 的 `bd8a1afff926c995b967e8fa831d6195543e18a4`。在 macOS arm64 實測 Go 1.23.12 與 1.27.4。建議保留 Rudy 的 `go 1.23.0` 目標。以下版本鎖在隔離測試範本，各管道實作時再把實際引入的版本加入根模組。未單獨執行 Go 1.23.0。

## 相容性判斷

| 候選與版本 | 宣告 Go | 1.23.12 | 1.27.4 | 交接決策 |
| --- | --- | --- | --- | --- |
| `github.com/openai/openai-go/v3` v3.44.0 | 1.22 | 通過 | 通過 | RU-08、09 以此版的兩個 service 為候選，顯式注入傳輸及重試設定 |
| `github.com/a2aproject/a2a-go/v2` v2.9.0 | 1.26.0 | Go 拒絕載入 | 兩種繫結通過 | RU-10 以標準庫實作外部 A2A 1.0，保留官方 SDK 為主要版對照。Corgi 專屬通訊仍使用官方 Corgi SDK |
| `github.com/santhosh-tekuri/jsonschema/v6` v6.0.3 | 1.21 | 通過 | 通過 | RU-16 可採用，結構驗證交給此套件，業務核對仍由消費端執行 |
| `go.opentelemetry.io/otel/trace` v1.38.0 | 1.23.0 | 通過 | 通過 | RU-17 選用追蹤介面，核心保留可停用的觀測介面，無須預設安裝匯出器 |

A01 的反例也包含 OpenAI v3.111.0、OpenTelemetry trace v1.48.0。兩者與 A2A v2.9.0 均實際回報 `requires go >= 1.26.0`。較早的 A2A v2.0.0 模組宣告也需要 Go 1.24.4（只查 Go Proxy 的 `v2.0.0.mod`，未做行為測試）。將 v2.9.0 引入單一模組會排除仍使用 Go 1.23～1.25 的消費端，包含只達 Bloodhound 宣告下限 1.25.0 的建置環境。若改採該版，應重新評估最低版本並更新發布承諾。

## 合成探針結果

- **A05、A07 模型**　[模型探針](../../../tests/p0/toolchain/testdata/core_test.go)注入自訂 `http.Client`。Chat Completions 持續回 429 時預設共送 3 次。加上 `option.WithMaxRetries(0)` 後只送 1 次，Responses 的 503 也只送 1 次。用 `openai.NewChatCompletionService` 與 `responses.NewResponseService` 避免 `NewClient` 自動載入環境憑證與標頭。兩條路徑各保留單一 `/deploy/v1/` 前綴，取得文字、用量與本例逐位元組相符的 `RawJSON()`。
- **A05、A09 外部 Agent**　[繫結探針](../../../tests/p0/toolchain/testdata/a2a_test.go)驗證協定版本 1.0，關閉預設傳輸，分別以 `WithRESTTransport`、`WithJSONRPCTransport` 注入替身。HTTP+JSON 與 JSON-RPC 均辨識立即訊息及任務，503 各送 1 次。兩者把 `{"z":1.00, "a":2}` 解析成資料後再用 JSON 編碼都得到 `{"a":2,"z":1}`。須在轉型前保留待核對的成果原件，不可從解析後的物件重建。
- **串流中斷**　[傳輸替身](../../../tests/p0/toolchain/testdata/transport_test.go)在一個 SSE 事件後注入 `io.ErrUnexpectedEOF`。兩種模型 API 均先讀到文字片段再取得錯誤。兩種 Agent 繫結均先取得任務編號再取得錯誤。每案各送 1 次，後續處置依原任務查件。
- **結構與觀測**　記憶體內 Schema 接受含必填欄位的物件並拒絕缺欄物件。OpenTelemetry noop tracer 可從回傳的 context 取得同一個 span，未啟用記錄。

## 重播

在隔離的 Rudy 工作樹執行。原批號為 `p0-1223`，重播用新批號。首次需從 Go 模組來源取得相依。模型與 Agent 請求全部由記憶體替身處理。

```sh
toolchains="$HOME/.local/share/mise/installs/go"
bash scripts/isolated.sh RU-02 replay-01 bash tests/p0/toolchain/run.sh \
  "$toolchains/1.23.12/bin/go" "$toolchains/1.27.4/bin/go"
```

[執行腳本](../../../tests/p0/toolchain/run.sh)在 `RUDY_TEST_ROOT` 內建立臨時模組，檢查三個版本反例，再執行 `go test -mod=readonly -v ./...`。兩套測試分開解析，避免 A2A 的版本限制影響其餘候選。實測版本與 Go 驗證用的 h1 校驗碼分別見[共用相依](../../../tests/p0/toolchain/testdata/core.mod)、[共用校驗](../../../tests/p0/toolchain/testdata/core.sum)、[A2A 相依](../../../tests/p0/toolchain/testdata/a2a.mod)、[A2A 校驗](../../../tests/p0/toolchain/testdata/a2a.sum)。本卡工作樹與暫存資料由 PM 合流後統一清理。

本次只驗證選型。尚未驗證 Rudy 的端點授權、唯讀退避與整體期限、名片驗證、工具片段重組、無錯誤 EOF 缺少終態、完整 Schema 方言或實際觀測匯出。這些結果不代表 A01、A05、A07、A09 的候選版整體通過。
