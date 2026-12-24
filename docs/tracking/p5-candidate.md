# P5 整合候選版

RU-19 由本機 main `6738299` 開始，整合分支 `feature/ru-19`。目標是以同一份程式重跑 A01～A21，補齊尚未涵蓋的組合，交出 P6 使用的候選清單。沿用 Q1～Q48，只用合成資料，不呼叫付費服務。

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

## 進度（2026-12-24 暫停）

已完成：[封裝檢查](../../tests/candidate/check.sh)在 Go 1.26.0 與 Go 1.27.4（經公開模組代理）通過。外部消費端由 Git 提交取得 Rudy，執行全部範例，再以 `vendor` 在空快取下離線建置。植入錯誤校驗值會被擋下。植入「`model` 引用 `rudytest`」的反例結果見隔離目錄 `RU-19/logs/neg1.log`，須先確認是由預期的檢查擋下。

未完成：

1. 驗收者 `t3dk ru19-checks` 已暫停，工作樹 `~/workspace/worktrees/rudy/ru-19-checks`。以 `hc send t3dk` 請其接續，派工內容在 `~/workspace/tests/rudy/RU-19/brief.txt`。
2. 合入案例，處理不符之處，複核缺陷植入。
3. 建立 `CHANGELOG.md`，列出 Corgi SDK、協定版本、最低 Go 與升級步驟。
4. 以最終提交重跑 Go 1.26.12 整包競態、Go 1.27.4 與 1.26.0 整包、封裝檢查、`tests/ru13` 與 `tests/rudytest` 檢查。
5. 在本文件列出 A01～A21 的同版證據與候選清單，更新任務卡、驗收矩陣與交接，合回本機 `main` 並清理。
