# RU-20：真實 Corgi Gateway 驗收（A22）

以獨立程序的 Corgi Gateway、PostgreSQL 與 Redis，搭配走 Outbound 長輪詢的合成 Agent，只經 Rudy 公開介面驗收。建立測試資料使用 Gateway 管理 API，任務與子專案筆數直接查 Gateway 資料庫。只用合成資料。沒有 `run.sh` 設定的環境變數時案例全部略過。

## 執行

```sh
bash scripts/isolated.sh RU-20 <批號> bash tests/gateway/run.sh <Corgi 路徑> df0f16328cf4b87452bf1d6907dce1f186fe3e79
```

- 需要 Go 1.26（測試）、Go 1.27.5（編譯 Gateway，可用 `GATEWAY_GO` 指定）、本機 Docker、`openssl` 與 `python3`。
- 映像須已在本機：`postgres:17-alpine`、`redis:7-alpine`、`flyway/flyway:13.13.0`。
- 容器名稱以 `rudy-ru20-` 開頭，埠只綁 `127.0.0.1`，資料 bind mount 在批號目錄。結束時移除本次容器、資料庫、原始碼副本與執行檔，保留日誌。
- 第二個 `control-plane` Gateway 只供發布覆核的第二位管理者登入。
- 未使用物件儲存，成果為內嵌內容。

## 首次驗收的版本

| 項目 | 版本 |
| --- | --- |
| Rudy 產品程式 | 候選版 `50e04434f154`（測試在工作樹內執行，`tests/`、`docs/` 以外無差異） |
| Corgi Gateway | `df0f16328cf4b87452bf1d6907dce1f186fe3e79`，Go 1.27.5 |
| Corgi Go SDK | v0.1.0（`sdks/go` 子樹 `f72c5ab91390792e27f0c3032be148925aefb08b`） |
| a2a-go | v2.9.0 |
| 測試工具鏈 | Go 1.26.12 darwin/arm64 |

## 結果

2026-12-24 首次驗收，23 項全部通過。後續版本的重跑結果見各版紀錄。較早的 Corgi `1f1e4f76` 通過 22 項，`TestWildcardTargets` 失敗。

| 案例 | 內容 | 結果 |
| --- | --- | --- |
| `TestExistingProject` | 連線檢查、探索、名片與目的地核對，唯讀零任務 | 通過 |
| `TestSubproject` | 查找不建立、併發建案只有一案、子案探索與派工 | 通過 |
| `TestSubprojectLostReply` | 建案回覆遺失，同一呼叫內查回，建案請求一次 | 通過 |
| `TestSendWaitGet` | 送件、查件、中斷等待不取消、回條、原始數值、紀錄重載 | 通過 |
| `TestOutputSchema` | 成果不符 Schema，保留 `completed` | 通過 |
| `TestRunner` | 統一執行、`OnTask` 先於等待 | 通過 |
| `TestStream` | 串流送件一次、回呼順序、回條 | 通過 |
| `TestSubscribe` | 重新訂閱原任務，不送件 | 通過 |
| `TestLostReply` | 一般與串流送件回覆遺失，依訊息識別碼查回，不重送 | 通過 |
| `TestRecoverUnknownMessage` | 查無訊息為未知受理 | 通過 |
| `TestSameMessageID` | 同識別碼同內容得原任務，不同內容拒絕 | 通過 |
| `TestPausedAlias` | 停用 Agent 後目錄為 `paused`、拒新件、查件與查回可用 | 通過 |
| `TestDisabledPublication` | 覆核下架後拒新件，查回與完成可用 | 通過 |
| `TestUsage` | 完整、零值與缺值、未回報、失敗 | 通過 |
| `TestInputRequired` | 需要輸入時停止等待 | 通過 |
| `TestCancelAndStopEvidence` | 取消、停止、釋放分階段取得 | 通過 |
| `TestCancelLostReply` | 取消回覆遺失，查件確認，不重送 | 通過 |
| `TestWildcardTargets` | 金鑰 `targets` 為 `*` | 通過 |
| `TestInvalidKey` | 無效金鑰，零送件 | 通過 |
| `TestUnauthorizedProject` | 他案金鑰不能連線、送件或查件 | 通過 |
| `TestRevokedKey` | 撤銷後不能查件與送件，紀錄狀態保留 | 通過 |
| `TestUnpublishedAlias` | 未發布與不存在的別名，零送件 | 通過 |
| `TestBusinessContract` | 四種不符契約的輸入送件前拒絕，相符者完成 | 通過 |

## 不符與觀察

- **Corgi `df0f1632` 之前，`targets` 的 `*` 不生效。** `contracts/openapi-v1.json` 的 `WorkspaceGrant.targets` 寫明「單一 `*` 代表全部」。修正前以 `["*"]` 授權的金鑰，目錄為空、`Resolve` 得到 404。`internal/controlplane/services.go` 的 `restrictTargets` 把 `*` 當字面別名，只有空清單代表全部。
- **無效金鑰回 403。** 目錄端點回 403，Rudy 分類為 `PermissionDenied`，與未授權專案相同。資料面查件回 401，分類為 `AuthenticationFailed`。消費端無法在送件前區分金鑰無效與沒有權限。
- **下架的別名沒有代碼。** 覆核 `disable` 後回 404，Rudy 回 `InvalidRequest`、`SourceCode` 為空，與不存在的別名相同。`agent_paused` 只出現在停用 Agent 等仍列於目錄的情況。
- **停用 Agent 期間節點憑證也失效**，執行中的工作要重新啟用後才能交付。
- **Outbound 名片的業務契約**，須在 Agent 註冊後由管理端再編輯一次，發布版本才帶入。

## 未驗

TLS、HTTPS 代理與 mTLS 組合（本次為本機 HTTP）、直連上游 Agent 與群組、串流中途斷線、來源版本改綁另一個 Gateway、多副本、物件儲存、`corgi-bridge`、真實站台。
