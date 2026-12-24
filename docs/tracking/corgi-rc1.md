# Corgi RC1 對照

2026-12-24。Corgi 已將 RC1（`f061159d`）合入 `main`，Changelog 仍標示尚未發布，遠端沒有標籤。三項缺口的修正已壓成一筆 `b85909cf` 合入 `main` 並推送，**此為 Rudy 固定採用的版本**。內容與先前驗收的 `b70e4a97` 完全相同。RU-14 開始引用 SDK 時寫入 `go.mod`。

| 項目 | 值 |
| --- | --- |
| 提交 | `b85909cf6964c4b1dc5b9aa7a3f0a239898773cb` |
| `sdks/go` 子樹 | `bcdb52e7221d2b650c588d99b7392d593f1936bc` |
| Go 版本 | `v0.0.0-20261224000016-b85909cf6964` |
| 模組 | `h1:W2CgNLBEmBkL8ynjBTet8zJxh2uJDBG+HfqXb29M5o8=` |
| go.mod | `h1:gvtWWuphPzuP8veRElgeejY4iDvo7amZs+DlykPKC4A=` |

校驗值以 Go 1.26.12 從空快取自 GitHub 遠端下載計算。模組路徑 `github.com/whippet/corgi` 與實際儲存庫位置不同，仍須來源映射或消費端替換才能取得。本次只在子程序以 Git `insteadOf` 將 `https://github.com/whippet/corgi` 映射至 `git@github.com:kywk/corgi`。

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

## 驗證結果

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

目錄的 `nextCursor` 目前固定為空，非空的 cursor 會回 400，RU-14 以單頁處理。協商回條後，一般任務仍不保證帶用量，RU-15 以未知處理。
