# RU-03　Corgi 上游差異與重播

2026-12-23，Corgi 整合。以 `7d288704fdddcce726ccd9de247c3da67da5f199` 為唯讀基準。**RU-13 可先做上游修正。** 目前 Go SDK 缺少可用狀態、業務契約、名片驗證入口與成果原件，尚不能固定為 Rudy 正式相依。SDK 來源、校驗與連線重用實測見 [SDK 來源與重送](sdk-source.md)。

## 可重播證據

在 [RU-01](baseline.md) 建立的 macOS arm64 隔離工作樹執行。升級驗收中，Corgi 根模組與 SDK 模組各自使用 Go 1.26.12，開啟競態偵測，禁止自動換版。保留上游根模組的 `go.sum` 與指向內附 SDK 的 `replace`。以 `git archive` 匯出指定提交到 `~/workspace/tests/rudy/RU-03/go126-1223/`，只在副本加入 [3 份探針](https://github.com/kywk/rudy/tree/v0.2.0/tests/p0/corgi/testdata)。Gateway 使用實際處理器、合成授權和記憶體資料。以下重播命令須選新批號，可指定 `GATEWAY_GO`、`SDK_GO` 絕對路徑。原驗證從本機唯讀模組來源取件，缺少該來源時可改用核准的 Go Proxy。

```sh
PATH="$HOME/go/pkg/mod/golang.org/toolchain@v0.0.1-go1.26.12.darwin-arm64/bin:$PATH" \
  bash scripts/isolated.sh RU-03 replay-01 env GOFLAGS=-race bash tests/p0/corgi/replay.sh "$HOME/kywk/project/corgi"
```

[重播腳本](https://github.com/kywk/rudy/blob/v0.2.0/tests/p0/corgi/replay.sh) 列出完整測試篩選條件。實測控制面 4、資料面 9、Go SDK 8 個頂層案例通過。探針斷言的是指定版本的行為，包含成功重現的缺口。RU-13 在新版本建立相反斷言作為修正證據。本卡提供 A13、A16、A21 的部分證據。未啟動資料庫、真實 Gateway、外部模型或 Docker，未執行 Java 和 Node.js 測試，未驗正式發布或離線封裝。

## 逐項結果與責任

| 能力 | 證據與實測 | 接手工作 |
| --- | --- | --- |
| 探索與分頁 | `TestRudyDirectory`、`TestDiscovery`、`TestDiscoveryAndSend`。控制面 `internal/controlplane/consumer.go` 將 `catalog.AvailableAgent` 加上 `cardUrl`，共 9 欄。OpenAPI 的 `PublishedAgent` 只宣告 `alias`、`cardUrl`，Go 的清單及單筆也只留這兩欄。ETag、304 可用。契約有 cursor 與 nextCursor，但處理器回完整清單，非空 cursor 一律 400 | RU-13 對齊 `status`、`kind`、`businessContractSchema`、`a2aHttpUrl`、`a2aJsonRpcUrl`、`agentCardUrl`、`mcpUrl` 與正式分頁行為。RU-14 按身分、專案與查詢隔離快取。只有 available 能送新件 |
| 暫停與權限 | `TestRudyPaused` 在同一原件模擬 paused，Dispatcher 拒絕 invoke，允許有權者 Get 與解析 cancel。`store/routes.go` 依 Task ID 查原發布版本 | RU-14 按原紀錄及當下權限查件，保留讀取與取消的獨立授權。這裡未驗資料庫層的歷史版本與撤權 |
| 名片與金鑰 | `TestJWKS`、`TestListAndCancel` 的用戶端驗證 Gateway 簽章及兩個 1.0 介面。`TestRudyCardAndTransport` 顯示 Go SDK 對異來源名片在連線前拒絕，但同源未簽名的 recovery 宣告也會得到 true。SDK 有 FetchJWKS，SupportsRecovery 只讀能力 | RU-13 使官方 SDK 可取得並驗證名片、綁定同次使用的能力及介面。RU-14 核對信任金鑰、目的地、專案與別名，能力宣告不授權 |
| 建子案及查回 | `TestProvision` 驗 403、缺鍵 400、同鍵 201 再 200。`TestRudySubproject` 使用自訂傳輸，缺鍵零次，帶原鍵建案一次遇 EOF 後明確以 externalProjectId 查一次，取得 `subprojects[].id`、母案及外部識別碼 | RU-14 驗唯一對應、衝突與權限。不明時停在查回。預設傳輸另有下列風險 |
| 傳輸、限流 | `TestRudyCardAndTransport` 注入 RoundTripper，SendMessage 收 429 僅送一次，ProblemDetail 有 HTTP 狀態，缺 Retry-After。SDK 以 Timeout 覆蓋注入的 HTTP client，預設 30 秒含串流。`TestStreamMessage` 驗自訂 client、SSE 及 EOF | RU-13 處理 [重用連線的建案 POST 兩次、送件一次](sdk-source.md)，確保建立操作不在回應遺失時透明重送。保留 Retry-After 等必要標頭供 RU-07 判斷。串流由 Rudy 管理閒置期限 |
| 查回與訂閱 | `TestRecovery`、資料面 `TestRecovery*` 驗本地 outbound 才宣告、原 message ID 查回、unknown、撤權拒絕與重新訂閱。Go 的 GetTaskByMessageID 先重讀名片，unknown 回 nil，found 為摘要 | 沿用。RU-15 已有 ID 取完整 GetTask，無 ID 時先核對授權、名片與能力。暫停或無法重讀名片時不可假定未受理，禁止改派 |
| 回條與成果 | `TestNegotiatedEvidence`、`TestReceipt` 驗原始 JSON、任務與竄改。Go SDK 的 VerifyReceipt 可接收原始位元組，但 `TestRudyData` 證實 SendMessage、GetTask、SSE Next 三條路徑將 `9007199254740993` 解成浮點數，重編後為 `9007199254740992` | RU-13 讓一般與串流回傳保留各成果 data 原始位元組。RU-15 預設要求有效回條，驗證失敗仍保留 completed，不能重編 JSON 代替原件 |
| 取消與停止 | `TestListAndCancel` 驗受理後仍 working 與不可取消。`TestConfirmedStop` 驗取消單獨、只退出、時序逆轉及身分錯誤都為 false，三個時間依序完整且身分吻合才為 true | 沿用 CancelTask、GetTask、ConfirmedStop。RU-15 分開呈現取消、停止及資源回收，缺證待對帳 |
| 用量 | `TestSeam3KeyRingAuthUsageAndMultimodal` 證實合成 direct 用量入帳。`TestRudyUsage` 證實協商回條時 `routes.go` 的 attach 會重建 metadata，原 usage/v1 未保留。一般 Task 與串流事件不能假設一定帶用量 | RU-13 釐清下游授權可見的用量欄位，對齊查件與事件。RU-15 逐欄保留來源或未知，不把帳務入帳推定為回報值，不填零 |

## 工作樹差異與三語影響

開工時另以 `git diff -- contracts/openapi-v1.json internal/catalog/discovery.go sdks` 讀取差異。未提交版探索加入 resources，Go、Java、Node.js 的回條與停止查證將 `nodeId` 改為 `agentId`，測資同步變動。上表只採已提交版 `nodeId`。未提交內容未匯入、未驗收，不可交叉使用兩種測資。

RU-13 先重核當時的上游版本。Go 的 Agent 結構會遺失探索欄位，Java 以 JsonNode、Node.js 以一般物件解析，後兩者可攜帶多餘欄位，仍需同步驗型別、分頁及範例。三語共同檢查名片驗證、原始成果取用、限流標頭、回條欄位、查回與用量，分別測一般回應及串流。修改上游行為時同步更新 OpenAPI、SDK、指南、範例及整合案例。取得可校驗的正式相依後，才交 RU-14 接入。
