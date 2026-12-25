# 模組設計、發布與升級

Rudy 的正式模組路徑定為 `github.com/kywk/rudy`。本文件說明套件分工、版本政策、發布與升級。目前候選版為 `v1.0.0-rc.1`，內容見[變更紀錄](../CHANGELOG.md)。P0 的合成測試結果只適用於已驗證的相依樣本。

## 模組與套件

Rudy 使用獨立 Git 儲存庫，所有套件依[單一模組決策](adr/0008-single-go-module.md)共同發版。一般消費端使用 `runner.Runner{}.Run`，需要直接控制模型請求或 Agent 任務時，再引入專用套件。

| 位置 | 職責 |
| --- | --- |
| 根套件 `rudy` | 來源設定、共用請求、結果、錯誤及 `Runner` 介面 |
| `runner/` | 統一呼叫入口，實作 `Runner` |
| `model/` | 模型單輪請求、串流及工具呼叫格式 |
| `agent/` | Agent 送件、查件、等待、取消及查回 |
| `corgi/` | Corgi 專案、探索與官方 SDK 整合 |
| `internal/` | 傳輸、OpenAI 相容協定、A2A、驗證、重試及觀測實作 |
| `observe/` | 選用的 slog 觀測器，OpenTelemetry 位於 `observe/otelobserve/` |
| `rudytest/` | 供消費端測試匯入的三種模擬服務與故障案例 |
| `examples/`、`tests/`、`docs/` | 使用範例、測試案例與契約文件 |

消費端的測試程式可直接匯入 [`rudytest`](../rudytest/server.go)，用法見[測試範例](../examples/rudytest/consumer_test.go)。正式執行路徑不載入模擬服務。

## Go 版本與相依套件

**最低版本為 Go 1.26.0，建議工具鏈為 Go 1.26.12。** 2026-12-23 依開工後指示更新 Q36。原定 Go 1.23 的相容性評估發現，選用的官方 A2A v2.9.0、OpenAI Go v3.111.0 及 OpenTelemetry trace v1.48.0 皆宣告 Go 1.26.0。單一模組的下限適用所有管道。實際測試與校驗見 [RU-02](tracking/p0/toolchain.md)。

消費端須先讓建置環境、CI 與離線建置工具支援 Go 1.26 以上，再引入 Rudy 並核對模組宣告。Bloodhound 導入時由 1.25.0 升級到 1.26.0。

最低版和主要開發版須分別以指定的 Go 執行檔及 `GOTOOLCHAIN=local` 驗證。根模組的 `toolchain` 提供日常開發建議版本，不能替代最低版本實測。

| 用途 | 選擇原則 |
| --- | --- |
| HTTP、JSON、TLS | 優先採 Go 標準函式庫 |
| OpenAI 相容端點 | 優先評估官方 Go SDK 能否支援各 Gateway、Chat Completions 與 Responses API |
| 外部 A2A | 優先評估標準 A2A Go SDK 對 1.0、HTTP+JSON 與 JSON-RPC 的支援 |
| Corgi | 使用官方 Go SDK，通用缺口依[上游優先原則](adr/0003-corgi-sdk.md)處理 |
| JSON Schema | 選用成熟且通過契約案例的既有函式庫 |
| OpenTelemetry | 透過可選的觀測整合接入，核心可單獨運作 |

公開介面優先使用 Rudy 的型別。選用第三方套件前，須核對其逾時、預設重試及傳輸行為能否遵守[連線與執行規則](operations.md)。例如，底層 SDK 若自行重送推論請求，必須能關閉這項行為。

## 版本與交付

Rudy 採用語意化版本（Semantic Versioning）。各階段的相容性承諾如下。

| 版本 | 相容性承諾 |
| --- | --- |
| `v0.x.x` | 依導入結果在次版本調整介面，允許不相容變更並提供升級說明 |
| `v1.0.0-rc.1` | 固定候選介面，沿用 v0.2.0 的格式與行為。變動須另立候選版並重驗 |
| `v1.0.0` | 公開介面定版，開始承諾向下相容 |
| `v1.x.x` | 維持公開介面相容，新增功能或修正問題 |
| `v2.0.0` | 有重大不相容變更時升級主版本 |

每次發布附上[變更紀錄](../CHANGELOG.md)、Corgi SDK 相依版本、支援的協定版本、最低 Go 版本與必要升級步驟。消費端固定 Rudy 版本，各自安排建置與部署。

P5 完成可整合候選版本，P6 以同一候選版本驗證 Bloodhound 和真實 Corgi Gateway，通過後交付 `v0.1.0`。批次升級工具在 P7 交付。實際標記版本、推送及對外發布須有相應授權，逐步做法見[維護手冊](maintenance.md#發布版本)。各版必要證據與選驗範圍見[驗收矩陣](requirements/acceptance.md)。

### 相容範圍

`v1.0.0` 起，同一主版本依下表維持相容。候選版 `v1.0.0-rc.1` 已按此範圍固定[介面清單](../tests/api/api.txt)及[保存樣本](../tests/api/testdata)，與 `v0.2.0` 相同。Rudy 宣告使用 Corgi Go SDK v0.1.0，升版須重驗公開介面及真實 Gateway。

Corgi ADR-0021 已凍結三語 SDK 公開介面。明列 Go v0.1.0 行為與自動比對的補充承諾在 Corgi 提交 `641af03c`，已合回 Corgi main 並生效。先維持 v0.1.x，避免只為版號更動相依。SDK v1 另案決定。

| 內容 | 承諾 |
| --- | --- |
| 公開套件的名稱、型別與常數值 | 不移除、不改型別或數值。結構可能增加欄位，請使用具名欄位的字面值 |
| 既有函式與方法 | 簽章不變，不增加可變參數。需要新選項時另加方法 |
| `Runner`、`CredentialResolver`、`Observer` | 不增加方法 |
| `Target`、`TaskRecord` | 維持可用 `==` 比較。比較的是欄位值，停止證據為指標，經 JSON 還原後不相等 |
| `Status` | 不增加值 |
| `ErrorKind`、`EventKind`、`Capability`、`Protocol`、`SourceKind` 等其他列舉 | 既有值不變，可能增加新值。`switch` 須有預設分支 |
| `Source`、`TaskRecord`、`Result` 的 JSON | 鍵等於 Go 欄位名稱，期限為奈秒整數，`ErrorKind` 為數字。可能增加鍵，既有鍵的名稱與意義不變 |
| `Reason*`、`Code*` 常數，以及 `refusal`、`tool_calls`、`TASK_STATE_*` 代碼 | 字串不變。其他由來源提供的 `SourceCode` 不在承諾內 |
| `Result.Metadata` 的 `a2a.state`、`a2a.contextId`、`a2a.timestamp`、`model.refusal` | 名稱與意義不變。`a2a.` 與 `model.` 開頭的其他名稱保留給 Rudy 日後使用。來源自填的同前綴內容可能原樣出現，不可視為 Rudy 的判斷。`model.refusal` 只對模型來源有意義 |
| Corgi 的 `Target.Endpoint` | 維持 `{Gateway}/v1/projects/{專案}/agents/{別名}/http/v1`，已保存的紀錄可繼續查件 |
| 觀測的操作、屬性與指標名稱 | 既有名稱不變，可能增加 |
| 最低 Go 版本 | 只在次版本提高，並列在變更紀錄 |

下列內容不在承諾內：`Error.Reason` 與 `Error()` 的文字、`internal` 套件、`rudytest` 的模擬行為，以及 `rudy-upgrade` 的設定與報告格式。`rudytest` 的公開名稱仍維持相容。修正安全問題或協定錯誤時，可能改變原本不正確的行為，並在變更紀錄說明。

- **保存設定**　載入設定檔時使用 `json.Decoder.DisallowUnknownFields`，避免拼錯欄位而失去安全限制。欄位名稱不分大小寫，同義的鍵並存時採最後一個。
- **保存任務紀錄**　須容許未知的鍵，才能讀取較新版本寫出的紀錄。降回舊版前，先確認舊版支援所用的設定。
- **比對基準**　每次發布以 `tests/api` 核對公開介面，以固定樣本核對 JSON 格式。

### 發布來源與離線建置

一般環境透過版本化的 Go Module 取得 Rudy。企業環境可使用 Git Mirror 或 Go Module Proxy。無法連外的建置環境可使用 `vendor` 或包含固定版本依賴的可重現封裝。

驗證發布物時，使用沒有相鄰 Rudy 與 Corgi 原始碼目錄的乾淨消費端。正式發布不得依賴開發機的絕對路徑。[封裝檢查](../tests/candidate/check.sh)從指定提交產生正式模組，由外部消費端下載並執行範例，再以 `vendor` 在空快取下離線建置。在末端加上版本標籤，即以正式版號預演，不會更動來源儲存庫：

```sh
bash scripts/isolated.sh RU-29 pack-01 bash tests/candidate/check.sh "$(git rev-parse HEAD)" https://proxy.golang.org v1.0.0-rc.1
```

若消費端已有指向內附 Corgi SDK 的 `replace`，升級報告須核對實際採用的版本，避免僅憑 Rudy 宣告的版本判斷相容性。

## 跨專案批次升級

`cmd/rudy-upgrade` 準備變更並彙整結果，與執行期 SDK 分離，各消費端保留合併與部署權。RC 已可由指定的模組代理取得時，在 Rudy 原始碼目錄執行，支援 macOS 與 Linux：

```sh
go run ./cmd/rudy-upgrade inventory -config projects.json -out <新目錄> -rudy v1.0.0-rc.1
go run ./cmd/rudy-upgrade prepare -config projects.json -out <另一個新目錄> -rudy v1.0.0-rc.1
```

先用 `inventory` 查看版本差異與阻礙，再用 `prepare` 更新並執行回歸。設定檔列出各專案的儲存庫、模組與檢查命令，格式與各項規則見[介面約定](tracking/p7.md#ru-23-介面約定)。檢查命令會實際執行，工具不是沙箱，只列入可信任的命令。

從 `<out>/report.md` 查看各案結果。採用時在該專案的新分支執行 `git apply <out>/<專案>/upgrade.patch`，再依該專案的流程審查、提交與部署。處理完後可直接刪除 `<out>`，其中含各案的模組與建置快取。

處理順序如下：

1. 盤點已導入 Rudy 的消費端、目前版本與依賴取得方式。
2. 比對目標版本、最低 Go 版本、協定與 Corgi SDK 差異，列出受影響的專案。
3. 逐案準備依賴更新，執行各自的回歸測試。
4. 產生逐案報告，列出原版本、目標版本、實際相依版本、變更摘要、通過項目、失敗原因及未驗證項目。
5. 預設停在可供專案審查的變更與報告，不自動合併或部署。

例如，一個消費端通過回歸、另一個仍引用舊版 Corgi SDK 時，報告須分別列出兩者結果，讓前者可獨立決定是否採用新版。

## 共用測試與驗證

一般 CI 僅用合成資料與模擬服務，不需要真實 API Key，也不產生推論費用。Rudy 與消費端共用模擬服務及故障案例，消費端另驗自己的業務規則。

| 測試層次 | 驗證重點 |
| --- | --- |
| 模擬 LLM Gateway | Chat Completions、Responses、文字串流、工具呼叫與結構化輸出 |
| 模擬 A2A Agent | 立即回覆、非同步受理、查件、取消與串流中斷 |
| 模擬 Corgi Gateway | 探索、子專案、執行回條、任務恢復與停止查證 |
| 故障模擬 | 逾時、斷線、限流、回應遺失。驗證可重試的查詢有上限，推論與派工不會自動重送 |
| 契約測試 | 各協定版本的輸入、輸出、錯誤分類與驗證行為 |
| 實機整合 | 另行啟用，記錄實際驗證的 Gateway、Agent 與版本，和模擬結果分列 |
| 消費端回歸 | 各產品升級後的原有業務行為、獨立部署與未啟用管道的隔離 |
