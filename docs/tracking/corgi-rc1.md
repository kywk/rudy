# Corgi RC1 對照

2026-12-23 唯讀核對。Corgi 已將 RC1 合入 `main` 與 `develop`，版本為 `1.0.0-rc.1`，Changelog 仍標示尚未發布，遠端沒有標籤。Rudy 的候選版由 `7d288704` 改為下列提交，尚未加入 `go.mod`。

| 項目 | 值 |
| --- | --- |
| 提交 | `f061159d37d51c4731b456ea0e9ce77ecd2db9ce` |
| `sdks/go` 子樹 | `457a722f0692ef52e2ed4651b2258f990b9f1509` |
| Go 版本 | `v0.0.0-20261223083758-f061159d37d5` |
| 模組 | `h1:jhb/vDVED2B4+iAxZ0KVT21lZP0wifweTs9hahJ24Zk=` |
| go.mod | `h1:gvtWWuphPzuP8veRElgeejY4iDvo7amZs+DlykPKC4A=` |

校驗值由本機 Git 物件計算，以 Go 1.26.12 從空快取下載、核對並建置通過。模組路徑 `github.com/whippet/corgi` 與實際儲存庫位置不同，仍須來源映射或消費端替換才能取得。

## 影響 Rudy 的變更

- **v1 契約凍結。** REST、A2A 擴充、事件與三語 SDK 的公開介面只能疊加。Rudy 之後升級同為 v1 的版本時，要略過不認得的欄位與列舉值。
- **最低 Go 1.26.0**，與 Rudy 及 `a2a-go` v2.9.0 相同，可在同一模組使用。
- **回條與停止證據的 `nodeId` 改為 `agentId`。** SDK 與 Gateway 須一起更新。`ConfirmedStop` 需要任務、執行與 Agent 三個識別碼，RU-15 將 Agent 識別碼保存於 `Target.AgentID`。
- **探索欄位補齊。** `Agent` 提供 `Status`、各介面網址、`BusinessContractSchema` 與 `Resources`，RU-14 可直接判斷是否可用。目錄的 `agentCardUrl` 已移除，改讀 `cardUrl`。
- **`ProblemDetail.RetryAfter`** 提供等待秒數。
- **新增 `resources/v1`。** SDK 的 A2A 請求會要求這項擴充，`UsedResources` 可讀取執行使用的 Skill 與 Harness 版本。未回報載入不代表任務失敗。RU-15 放入結果 metadata，不影響任務或驗證狀態。

## 驗證結果

均使用 Go 1.26.12 與合成資料。未執行 Java、Node.js、資料庫或真實 Gateway 驗收。

```sh
bash scripts/isolated.sh RU-13 <批號> bash tests/ru13/check.sh <Corgi 路徑> f061159d37d51c4731b456ea0e9ce77ecd2db9ce
```

| 檢查 | RC1 結果 |
| --- | --- |
| Go SDK 自有測試（競態偵測） | 6 項通過 |
| Gateway A2A 資料面既有案例與兩項 Rudy 探針 | 9 項通過。協商回條後，一般任務仍不保證帶用量 |
| P0 控制面探針 | 無法編譯，因為 `agentCardUrl` 已移除。未重跑，改由下列探索檢查核對 SDK |
| 探索欄位、429 等待時間、送件斷線只送一次 | 通過 |
| 未簽名名片、建案斷線、成果原始位元組 | **未通過**，見下節 |

在缺口修正前，檢查腳本**應回傳非零**。

## 剩餘缺口

三項都能以疊加方式修正，不違反凍結規則。須由 Corgi 同步 Go、Java、Node.js 的實作、測試與文件，Java 與 Node.js 是否有相同問題尚未驗證。

1. **名片未驗證就採用查回能力。** `SupportsRecovery` 只讀名片內容，沒有簽章也回傳 true。需要能以 Gateway 金鑰驗證名片的公開方法，並讓查回使用驗證過的名片。
2. **建子案可能送出兩次。** 重用的連線在回應前中斷時，Go 的 HTTP 用戶端會重送帶冪等鍵的請求，第二次成功後呼叫端看不到第一次中斷。需要讓建案請求只送一次並回報錯誤。
3. **成果數值會改變。** `SendMessage`、`GetTask` 與串流將 `9007199254740993` 解成 `9007199254740992`，重新編碼後無法驗證回條。需要保留各成果的原始位元組。

目錄的 `nextCursor` 目前固定為空，非空的 cursor 會回 400，RU-14 以單頁處理。

解除 RU-13 的條件是上述檢查全部通過、三語驗收完成，並取得可校驗的固定版本。
