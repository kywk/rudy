# P5 整合候選版

RU-19 於 2026-12-24 完成，由本機 main `6738299` 開始。首版候選程式為 `1231d77`。P6 導入時補上回應上限、JSON 物件模式與 `localhost` 限制，候選程式更新為 `50e0443`，A01～A21 以新版重跑通過，A02 的產品部分留待 RU-21。沿用 Q1～Q48，只用合成資料。`main` 已於 2026-12-24 公開推送，尚未建立版本標籤。

## 候選清單

| 項目 | 值 |
| --- | --- |
| 提交 | `50e04434f154fb2acc007c162f24dd8a02edbf32` |
| Go 模組版本 | `v0.0.0-20261224060041-50e04434f154` |
| 模組校驗值 | `h1:0qjnf9qyrHa2SKoMlUxlISV8RAojQMFGaUgti1Sf1XI=` |
| go.mod 校驗值 | `h1:W/FR1CQYKknLE5cL8JTw3tZedrLKqA5/3KS/xVn0lec=` |
| Go | 最低 1.26.0，工具鏈 1.26.12，另驗 1.27.4 |
| Corgi Go SDK | `github.com/kywk/corgi/sdks/go` v0.1.0，見[來源與校驗](corgi-rc1.md) |
| 其他直接相依 | a2a-go v2.9.0、openai-go v3.111.0、jsonschema v6.0.3、OpenTelemetry v1.48.0 |
| 協定 | Chat Completions、Responses、A2A 1.0（HTTP+JSON、JSON-RPC）、Corgi v1 |

後續提交若只改文件，候選程式不變。修改程式、測試工具或相依時，須更新本表並重驗受影響案例。

## 同版驗證

| 檢查 | 結果 |
| --- | --- |
| Go 1.26.12 整包競態測試、`go vet`、格式、相依差異與模組校驗 | 23 個測試套件通過，無資料競態。未啟動 Gateway 時 `tests/gateway` 的案例略過 |
| Go 1.27.4 整包測試與 `go vet` | 通過 |
| Go 1.26.0 整包建置、測試與 `go vet` | 通過 |
| [封裝檢查](../../tests/candidate/check.sh)，Go 1.26.0 與 1.27.4 | 通過，兩版取得的模組校驗值相同。首版另以公開模組代理下載相依，新版沿用相同相依，改由本機來源取得 |
| 官方 SDK v0.1.0 的 [RU-13 契約案例](../../tests/ru13)與[模擬服務案例](../../tests/rudytest) | 5 項與 12 項通過 |

以上均設定 `GOTOOLCHAIN=local`，在 macOS arm64 執行。

## 案例證據

| 案例 | 證據 |
| --- | --- |
| A01 | 上表三個 Go 版本 |
| A02 | [tests/runner](../../tests/runner) 核對未選用的來源零連線、不取憑證，[封裝檢查](../../tests/candidate/check.sh)核對單一管道不載入其他 SDK。關閉 AI 時產品原功能可用，屬產品行為，由 RU-21 驗證 |
| A03 | [設定](../../validate_test.go)、[tests/runner](../../tests/runner)、各管道的設定案例 |
| A04 | [tests/candidate](../../tests/candidate/connection_test.go) 的五種協定連線組合，[傳輸案例](../../internal/transport/client_test.go)的位址政策 |
| A05 | [重試](../../internal/retry/retry_test.go)、[tests/model](../../tests/model)、[tests/agent](../../tests/agent)、[tests/corgi](../../tests/corgi) |
| A06 | [13 類錯誤](../../tests/candidate/errors_test.go)與[來源資訊](../../tests/candidate/source_info_test.go) |
| A07、A08 | [tests/model](../../tests/model) |
| A09 | [tests/agent](../../tests/agent) |
| A10、A11、A12 | [tests/agent](../../tests/agent)、[tests/corgi](../../tests/corgi)、[tests/runner](../../tests/runner) |
| A13 | [Corgi 對照](corgi-rc1.md)與 [RU-13 契約案例](../../tests/ru13) |
| A14、A15 | [tests/corgi](../../tests/corgi) |
| A16 | [tests/corgi](../../tests/corgi)、[tests/runner](../../tests/runner) |
| A17 | [tests/runner](../../tests/runner)、[切換來源範例](../../examples/runner/report_test.go) |
| A18、A19 | [tests/observe](../../tests/observe)、[tests/corgi](../../tests/corgi)、[internal/telemetry](../../internal/telemetry/telemetry_test.go) |
| A20 | 整包競態測試、[tests/rudytest](../../tests/rudytest)、封裝檢查的外部專案 |
| A21 | [封裝檢查](../../tests/candidate/check.sh)、[變更紀錄](../../CHANGELOG.md) |

## 驗收結果

- **獨立驗收**　驗收者以文件為準撰寫 A04、A06 案例，首次對產品執行即通過，沒有發現不符。植入 27 項缺陷，新案例抓到 25 項，其餘 2 項由 `tests/runner` 抓到。
- **封裝檢查的反例**　植入錯誤校驗值、讓 `runner` 載入 `rudytest`，兩者都被擋下。
- **PM 複核**　移除一項「關閉 AI」案例，因為它不經過 Rudy，無法偵測退化。封裝檢查原本會漏判替換設定，已修正。

## 未驗與限制

- 未連真實模型與 Agent，只在 macOS arm64 執行。真實 Gateway 見 [RU-20 結果](p6.md#ru-20-結果)。
- TLS、mTLS 與代理的組合只驗一般請求，未驗串流。代理只驗 HTTPS。
- 連線反例假設本機的 `localhost` 同時解析到 IPv6，沒有 IPv6 的環境會失敗。
- 每次請求都開新連線。連續重跑整包測試前，須等 macOS 的臨時埠釋放。

## 分工

| 負責人 | 範圍 | 可寫路徑 |
| --- | --- | --- |
| PM（Claude Opus 5.6） | 封裝檢查、Changelog、候選清單、修正與整合 | 下列以外的路徑 |
| 驗收者（Claude Sonnet 5.6） | 連線組合、錯誤分類、關閉 AI 的黑箱案例 | `tests/candidate/*.go` |

## 驗收約定

案例一律由公開介面 `runner.Runner` 與 `rudy.Source` 驅動，不引用 `internal/`。預期值取自[連線與執行規則](../operations.md)、[呼叫契約](../consumer-contract.md)與[驗收矩陣](../requirements/acceptance.md)。

**連線組合（A04）** 對 `chat_completions`、`responses`、A2A 兩種通訊方式及 Corgi 各走一次完整的 `Run`：

- HTTPS 來源搭配自訂 CA，並要求用戶端憑證（mTLS）。非機密標頭與憑證送達來源。
- 同一組設定改經 HTTPS 代理的 CONNECT。來源的憑證、標頭與用戶端憑證不得出現在代理。
- 反例：未提供 CA、未提供用戶端憑證、代理未核准、名片或目錄把目的地指向未核准位址、來源要求重新導向。均不得把憑證送到被拒的目的地，推論與送件至多一次。

**錯誤分類（A06）** 13 類錯誤各至少由一種來源經 `Run` 觸發，以 `errors.Is` 辨識。來源有提供時核對 HTTP 狀態碼、來源代碼、追蹤識別碼與等候提示。送件逾時保留 `unknown` 且沒有任務識別碼，查件逾時保留原任務識別碼。

**關閉 AI（A02）** 產品沒有設定來源時，業務流程照常完成，三種模擬服務的連線數均為零。只啟用其中一種時，其餘兩種為零。

已有案例涵蓋的行為不重複撰寫，參考 `tests/runner`、`tests/agent`、`tests/corgi`、`tests/model`。
