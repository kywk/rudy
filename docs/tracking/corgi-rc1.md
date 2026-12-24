# Corgi RC1 對照

2026-12-24。Corgi 已將 RC1（`f061159d`）合入 `main`，Changelog 仍標示尚未發布，三項缺口的修正已壓成一筆 `b85909cf` 合入 `main` 並推送，內容與先前驗收的 `b70e4a97` 完全相同，RU-14 以此版開發。之後補上[用量與暫停時查回](#用量與暫停時查回)，RU-15 至 RU-18 以 `fef9d837` 驗收。使用者隨後同意[改用正式模組路徑](#正式模組路徑)，**Rudy 現在固定採用 `github.com/kywk/corgi/sdks/go` v0.1.0**。

| 項目 | 值 |
| --- | --- |
| 標籤 | `sdks/go/v0.1.0` |
| 提交 | `1f1e4f76588b2efd73f5cba9ca4ee2a244da7077` |
| `sdks/go` 子樹 | `f72c5ab91390792e27f0c3032be148925aefb08b` |
| 模組 | `h1:QZuwRE8PVr5P9PAUy3K9KtTh3BChgNQIZv5GXZDMdXw=` |
| go.mod | `h1:bJZXxGHJaKH1RP0m2mgPtyGJjPltQsg70wQIWRmzrxM=` |

## 正式模組路徑

原路徑 `github.com/whippet/corgi/sdks/go` 沒有對應的儲存庫，須設定來源映射才能下載，而且 `github.com/whippet` 是既有的 GitHub 帳號。2026-12-24 改為實際儲存庫的路徑並以標籤發布。公開型別與行為和 `fef9d837` 相同，Corgi 主程式仍使用原模組名稱。

- **公開取得**　Go 1.26.12 在全新快取、沒有來源映射的環境，經公開模組代理與校驗服務取得 v0.1.0。校驗值與 Rudy 的 `go.sum` 一致，Rudy 可完整下載並建置。
- **Corgi**　`integration/gateway-v1.sh` 的 32 個套件通過，四種模式可啟停。首次執行時 worker 模式未在 10 秒內就緒，當時主機負載偏高。單獨重跑該段，新舊版本各三次均正常，完整腳本重跑也通過。
- **Rudy**　Go 1.26.12 整包競態測試、Go 1.27.4 整包測試、[RU-13 契約案例](../../tests/ru13)與[模擬服務案例](../../tests/rudytest)通過。

標籤不可移動或重建，修正時發布下一個版本。

## 影響 Rudy 的變更

- **v1 契約凍結。** REST、A2A 擴充、事件與三語 SDK 的公開介面只能疊加。Rudy 之後升級同為 v1 的版本時，要略過不認得的欄位與列舉值。
- **最低 Go 1.26.0**，與 Rudy 及 `a2a-go` v2.9.0 相同，可在同一模組使用。
- **回條與停止證據的 `nodeId` 改為 `agentId`。** SDK 與 Gateway 須一起更新。`ConfirmedStop` 需要任務、執行與 Agent 三個識別碼，RU-15 將 Agent 識別碼保存於 `Target.AgentID`。
- **探索欄位補齊。** `Agent` 提供 `Status`、各介面網址、`BusinessContractSchema` 與 `Resources`，RU-14 可直接判斷是否可用。目錄的 `agentCardUrl` 已移除，改讀 `cardUrl`。
- **`ProblemDetail.RetryAfter`** 提供等待秒數。
- **新增 `resources/v1`。** SDK 的 A2A 請求會要求這項擴充，`UsedResources` 可讀取執行使用的 Skill 與 Harness 版本。未回報載入不代表任務失敗。RU-15 放入結果 metadata，不影響任務或驗證狀態。

## 三項修正

既有公開方法、回傳型別與預設行為不變，只新增介面。

| 缺口 | 修正 | Rudy 接入方式 |
| --- | --- | --- |
| 未簽名名片也採用查回能力 | 新增 `VerifyCard`、`GetCard` 與選用的 `Client.CardKeys` | 預設不驗證，**RU-14 一律設定 `CardKeys`**。未通過為 `ErrUnverifiedCard`，且不送出查件 |
| 建子案可能送出兩次 | 送出後斷線只送一次並回報錯誤 | 依原鍵查回，不自動再建 |
| 成果數值會改變 | 新增 `SendMessageRaw`、`GetTaskRaw`、`CancelTaskRaw`、`NextRaw` 與 `OutputData` | RU-15 以原始內容保存成果與驗證回條，不用原方法解析的數值 |

Go 的建子案行為有可觀察差異：先前斷線後可能暗中重送並成功，現在會回報錯誤。Java 與 Node.js 原本就只送一次。

## 用量與暫停時查回

使用者於 2026-12-24 決定由上游補上，並同意推送至 `main`。v1 契約只疊加，資料庫 schema 未變。

| 缺口 | 修正 | Rudy 接入方式 |
| --- | --- | --- |
| 用量只寫入帳本 | 協商 `usage/v1` 後，完成的任務附上最近一次執行的用量。SDK 預設協商，新增 `ReportedUsage` | RU-15 記為來源回報，未回報與零分開 |
| 暫停時無法依訊息識別碼查回 | Gateway 依任務建立時的版本判斷，SDK 新增不取名片的 `RecoverTask` | RU-15 查回一律使用，送件前另以 `Resolve` 驗證名片 |

失敗與取消的任務不記錄用量。由直連 Agent 執行的任務不記錄訊息識別碼，無法查回。

獨立驗收以 Go 1.27.5、PostgreSQL 與 Redis 執行完整 `integration/gateway-v1.sh`，367 項通過、無略過，四種模式可啟停。Go SDK 以 1.26.12 與 1.27.5、Java 21、Node.js 22 全數通過，公開介面只有新增。植入 28 項缺陷，抓到 27 項，其餘 1 項與原行為等效。`main` 的 CI 通過。[模擬服務的官方 SDK 案例](p5.md#結果)以 `fef9d837` 重跑通過。未驗多副本、新舊 Gateway 並存與真實站台。

## 驗證結果

以下為 `b85909cf` 的紀錄。


均使用合成資料。

```sh
bash scripts/isolated.sh RU-13 <批號> bash tests/ru13/check.sh <Corgi 路徑> b85909cf6964c4b1dc5b9aa7a3f0a239898773cb
```

| 檢查 | 結果 |
| --- | --- |
| Rudy 反例檢查（Go 1.26.12） | 五項全過，結束碼 0 |
| 以 RC1 原測試檔執行新 SDK | Go 6、Java 6、Node.js 7 項全過 |
| 新 SDK 完整測試 | Go 競態偵測、Java 12、Node.js 13 項全過。Java 使用 JDK 21，Node.js 使用 22 |
| 公開介面比對 | `go doc`、`javap` 與 Node.js 匯出均只有新增 |
| Gateway 實際簽出的名片 | 三語皆可驗證，竄改與空公鑰皆拒絕 |
| Corgi `integration/gateway-v1.sh`（Go 1.27.5、PostgreSQL、Redis） | 契約凍結檢查與 32 個套件通過，四種模式可啟停 |

未驗 JDK 17、Node.js 20 執行期與部署後的 Gateway。

## 固定版本的核對

`b85909cf` 於 2026-12-24 由遠端下載核對，重跑 Rudy 反例檢查五項與[模擬服務的官方 SDK 案例](p5.md#結果)均通過，Corgi `main` 的 CI 也通過。上表其餘檢查以內容相同的 `b70e4a97` 執行，未重跑。

目錄的 `nextCursor` 目前固定為空，非空的 cursor 會回 400，RU-14 以單頁處理。Agent 沒有回報時任務不帶用量，RU-15 以未知處理。
