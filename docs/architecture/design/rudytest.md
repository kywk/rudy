# 模擬服務

公開介面見 [rudytest](../../../rudytest/server.go)。

## 共用行為

- 只監聽本機回送位址。`Source` 通過 `Validate`，以合成憑證連線，`ID` 為 `rudytest-model`、`rudytest-agent` 或 `rudytest-corgi`，`Version` 為 `1`。除 Corgi 公鑰端點外，憑證不符回 401。
- 每個收到的請求先記錄再處理，因此故障與被拒的請求都計入 `Count` 與 `Requests`。被撤銷憑證時不消耗 `Fail` 排定的故障，也不建立任務。
- `Fail` 與 `Reply` 多次呼叫時依序附加。故障只影響指定操作。`LoseResponse`、`Interrupt` 會先完成處理，任務已建立。`Disconnect`、`Stall`、`Malformed` 與錯誤狀態不處理請求，不建立任務，也不消耗 `Reply`。
- `Interrupt(n)` 送出 n 個完整事件後中斷。事件數不足 n 時送完全部事件再中斷，不送正常結尾。`Interrupt(0)` 送出串流標頭後中斷。負數視為零。
- 錯誤本文符合各服務的協定。A2A JSON-RPC 的限流與服務不可用以 HTTP 狀態碼表示。串流與訂閱在送出事件前失敗時，同 a2a-go：`Accept` 含 JSON 類型才以一般錯誤回覆，否則以 HTTP 200 的事件串流送出一筆錯誤事件。
- 測試結束時關閉服務，進行中的 `Stall` 不得讓測試卡住。並行使用通過競態偵測。
- 錯誤用法（不支援的協定、對不存在的任務呼叫 `ConfirmStop`）使測試失敗。

## 模型

- 支援 Chat Completions 與 Responses 的一般與串流推論，以及 `GET /models`。`Source` 含模型名稱 `rudytest-model`，端點帶路徑前綴 `/v1`。
- 回報用量時依協定附上輸入、輸出與總數，只有其中一項時另一項與總數不出現。串流用量遵守各協定，Chat Completions 只在請求要求時送出。
- 文字與工具參數長度大於一個字元時至少分成兩段。拒答與工具呼叫的結束原因依協定。

## Agent

- 名片在 `/.well-known/agent-card.json`，預設已簽章並宣告串流，只列出設定的繫結。`SignedSource` 附上驗證所需的金鑰參照。
- 每次送件建立新的任務，識別碼為 `task-1` 起的流水號。A2A 沒有依訊息識別碼去重，重送會建立第二個任務，測試可據此發現重送。
- `Working` 為 n 時，送件回覆與前 n 次查件為執行中，之後為最後狀態。串流與訂閱依序送出任務、執行中狀態、成果與最後狀態，送完即視為到達最後狀態。查件與串流的成果相同。最後狀態事件送出前就中斷的串流，不改變查件的進度。
- 取消未結束的任務會成為 `TASK_STATE_CANCELED`。已結束的任務無法取消，回協定的不可取消錯誤。不存在的任務回協定的找不到錯誤。
- `Message` 非空時，一般與串流送件都直接回覆訊息。

## Corgi

- 依[Corgi 整合契約](../../corgi-integration.md)與 [RC1 對照](../../tracking/corgi-rc1.md)列出的提交實作 v1 契約的下列部分：目錄列表與 ETag、單一別名、公鑰、簽章名片、HTTP+JSON 的送件、串流、查件、訂閱、取消、依訊息識別碼查回，以及子專案的建立、列表與查詢。以官方 Go SDK 核對，SDK 不加入本模組相依。
- 母專案識別碼為 `project-1`，別名為 `summary`。名片宣告 recovery/v1、receipt/v1、usage/v1，網址符合 SDK 的來源檢查。名片的介面網址以 `/http/v1` 結尾，目錄的 `a2aHttpUrl` 以 `/http` 結尾，兩者同真實 Gateway。
- 同一訊息識別碼重送相同內容時沿用原任務，內容不同則回 `idempotency_conflict`。`Pause` 後別名狀態為 `paused`，名片回 404，新訊息被拒，已有任務可查件與取消。官方 SDK 依訊息識別碼查回時會先取名片，暫停期間須改用不取名片的 `RecoverTask`。
- 子專案依 `Idempotency-Key` 與外部識別碼防重。相同鍵與內容回傳原案，相同鍵不同內容回 409。子專案內可用同一別名送件。
- 協商 `usage/v1` 且 `CorgiReply.Usage` 有值時，完成的任務附上用量。沒有回報的欄位不送出，沒有用量時省略整個鍵。
- 要求 `returnImmediately` 時，新任務先回 `TASK_STATE_SUBMITTED`，`Working` 為零則第一次查件即到達最後狀態。未要求時直接回最後狀態，`Working` 大於零則回執行中。
- 只有完成的任務帶成果，內容為 canonical JSON：物件鍵排序、移除空白，保留大整數原值。
- 憑證、權限、限流、控制面與排定的故障回 `application/problem+json`。內容衝突（HTTP 400）、找不到任務、不可取消與暫停拒送採 A2A 錯誤格式，原因在 `details[].reason`。公鑰端點不核對憑證，撤銷後仍可取得。
- 回條與停止證據的欄位名稱及簽章格式同契約。`ReceiptTampered` 的簽章有效，但 `outputSha256` 不符合成果。請求未協商回條擴充時不附回條。
- 模擬結果不代表真實 Gateway 已驗證，實機差異見[真實 Gateway 驗收](../../../tests/gateway/README.md)。

## 封裝

`model`、`agent` 與根套件不引用 `rudytest`。外部模組只需匯入 `github.com/kywk/rudy/rudytest` 即可使用，不需要其他服務或外部網路。
