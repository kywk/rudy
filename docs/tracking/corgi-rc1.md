# Corgi RC1 對照

2026-12-23。Corgi 已將 RC1（`f061159d`）合入 `main`，Changelog 仍標示尚未發布，遠端沒有標籤。Rudy 在其上修正三項缺口，提交於 Corgi 本機分支 `fix/sdk-evidence`，**尚未推送或合回**。目前的候選版如下，尚未加入 Rudy 的 `go.mod`。

| 項目 | 值 |
| --- | --- |
| 提交 | `b70e4a971ad481b86e826ae8d77c3edf63f0080d` |
| `sdks/go` 子樹 | `bcdb52e7221d2b650c588d99b7392d593f1936bc` |
| Go 版本 | `v0.0.0-20261223130438-b70e4a971ad4` |
| 模組 | `h1:4U49OyPvsEn2x/HBTCfJHyKPh5QIqdG/zVHlCAienck=` |
| go.mod | `h1:gvtWWuphPzuP8veRElgeejY4iDvo7amZs+DlykPKC4A=` |

校驗值由本機 Git 物件計算，以 Go 1.26.12 從空快取下載、核對並建置通過。合回時若改變提交，須重新計算。模組路徑 `github.com/whippet/corgi` 與實際儲存庫位置不同，仍須來源映射或消費端替換才能取得。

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
bash scripts/isolated.sh RU-13 <批號> bash tests/ru13/check.sh <Corgi 路徑> b70e4a971ad481b86e826ae8d77c3edf63f0080d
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

## 解除 RU-13 的剩餘條件

1. 將 `fix/sdk-evidence` 合入 Corgi 並推送，取得可由消費端下載的提交或標籤。
2. 以該版本重跑上述檢查並更新校驗值。

目錄的 `nextCursor` 目前固定為空，非空的 cursor 會回 400，RU-14 以單頁處理。協商回條後，一般任務仍不保證帶用量，RU-15 以未知處理。
