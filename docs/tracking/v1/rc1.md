# Rudy v1.0.0-rc.1 驗收

2026-12-25，RU-29 開發代理，由 Rudy PM 另行安排獨立驗收。沿用 Q1～Q48。**唯一候選提交為 `746cba8b0cd598c185b55aaca5a70071a7ea7ba4`**，起點 `61c93a7`。本頁與交接屬後續文件提交，不可拿來標記這個候選版。

**2026-12-25 經使用者核准發布。** 標籤 `v1.0.0-rc.1` 指向上述候選提交，公開下載、外部範例與校驗值檢查通過。`@latest` 仍為 `v0.2.0`，改用 RC 須指定版號。未部署。

PM 獨立驗收在同一提交重跑 Go 1.26.0、1.26.12（競態）、1.27.5 各 27 個套件、vet、tidy、封裝預演，以及 Corgi `641af03c` 的 Gateway 23 項，均通過。Linux、弱點檢查與四案升級回歸採用本頁的開發驗收結果，沒有重跑。標籤內的 `docs/release.md` 仍寫 Corgi 承諾待合回，實際已於發布前生效，以 `main` 的文件為準。

## 候選內容

| 項目 | 固定值 |
| --- | --- |
| 模組 | `github.com/kywk/rudy v1.0.0-rc.1` |
| 模組校驗值 | `h1:aC1dHVUw8sxGMQ/Nfm3FFcd7T1wOY4hqGU62plT2dyY=` |
| go.mod 校驗值 | `h1:W/FR1CQYKknLE5cL8JTw3tZedrLKqA5/3KS/xVn0lec=` |
| Corgi Go SDK | `github.com/kywk/corgi/sdks/go v0.1.0`，`h1:QZuwRE8PVr5P9PAUy3K9KtTh3BChgNQIZv5GXZDMdXw=` |
| Gateway | Corgi `origin/main` 的 `03829057eb724dd83cd8661271699dc9b88989a3`，Go 1.27.5，SDK 子樹 `8499c6861d180319730c888d4c59930ec26d84cf` |
| 其他直接相依 | a2a-go v2.9.0、openai-go v3.111.0、jsonschema v6.0.3、OpenTelemetry v1.48.0，見 [go.mod](../../../go.mod) |

與 `v0.2.0` 逐檔比對，正式 Go 程式、go.mod、go.sum、JSON 樣本均相同。變更限於版本文件、介面清單與產生器的首行說明、Gateway 重播提交及兩支封裝腳本的 RC 版號檢查。無須改呼叫方式、設定或保存紀錄。

## 上游承諾與審查處置

- [G1～G3](review.md#發布前必須完成) 已於 [v0.2.0](v0.2.0.md) 補齊。本版依[相容範圍](../../release.md#相容範圍)重驗八個公開套件、錯誤與原因代碼、欄位、常數、可比較性、JSON 鍵與奈秒期限。介面表無新增、移除或改型別。G4 的 README、升級說明、呼叫契約、執行規則、變更紀錄與重播入口都在候選提交。
- 使用者已採用 C1～C5，另含 C6 的巢狀限制。A15 已有暫停後取消的自動測試。A18 的 `Estimated` 為保留值，公開操作只呈現來源回報或未知。Rudy、Corgi 都不管理消費端預算。
- Whippet 已合回 main，Bloodhound 已升至正式 v0.2.0。以正常產品入口與長任務驗收判定 A26，部署仍由各案決定。
- Corgi ADR-0021 原已涵蓋三語 SDK，原始 baseline 只比對 OpenAPI、環境變數與遷移檔摘要。補充承諾與逐項相依清單見 Corgi `641af03ca45ed912c4c438014b227b4d0fe0390e`。候選提交當時待合回。PM 已獨立驗收，現已核對 Corgi main 及 origin/main 均為該提交，承諾生效。相較 Gateway 驗收提交僅新增測試及文件。Go SDK 實作與 v0.1.0 一致，建議維持 v0.1.x，SDK v1 另案。
- 新比對讀取本地 Go 巢狀模組，對照已發布 v0.1.0 的匯出資料。簽章、JSON 鍵、擴充 URI 及直接轉型的 `AgentResource` 新增欄位四種反例皆被攔下。Go 傳輸另驗逾時與失聯不重送。Corgi 契約、設定及 Go SDK 競態、契約與 SDK vet、控制面、資料面、Java 16 項、Node.js 17 項通過。Java 與 Node.js 沿用行為測試，沒有新增靜態介面比對。三語 SDK、範例與整合呼叫方式未變。

## 重播與證據

在 macOS arm64 的 `~/workspace/worktrees/rudy/rc1` 使用 `bash scripts/isolated.sh RU-29 <新批號> <命令>`。先 unset GOROOT，指定版本的 bin 放在 PATH 最前，GOTOOLCHAIN=local、GOWORK=off。不同工具鏈逐一跑整包測試，避免同時執行多份 tests/corgi。逐版保留 `go list -m all`，以 `go mod verify` 核對來源。

| A01 與整包檢查 | 結果 |
| --- | --- |
| macOS arm64，Go 1.26.0、1.26.12、1.27.5 | 三版各 27 個有測試的套件通過，另有 7 個無測試套件。逐版建置、vet、tidy -diff、模組校驗通過，62 行相依清單一致。1.26.12 另跑整包競態通過 |
| 弱點 | 1.26.12、1.27.5 以 govulncheck v1.11.0 檢查，均無發現。依維護手冊未對最低版執行 |
| Linux arm64 | 以 golang:1.27.5-bookworm 容器掛載候選封存副本。Go 1.26.12 整包競態與 1.27.5 整包測試各 27 個套件通過，兩版建置、模組校驗、vet 通過 |

G5 與 A28 的開發驗收通過。下表與消費端結果均使用同一候選提交。一般整包測試會略過需要真實 Gateway 的案例，A22 另行執行。

| 案例 | 本次重驗依據 |
| --- | --- |
| A02～A06 | runner 與產品關閉 AI 案例、來源驗證、傳輸、重試及 tests/candidate。未啟用管道零連線，唯讀預設至多三次，推論及送件各至多一次，核對 13 類錯誤 |
| A07～A12 | tests/model、tests/agent、tests/corgi、tests/runner，含兩種模型協定、兩種 A2A 繫結、即時與非同步結果、重啟、取消、串流中斷與查回 |
| A13 | `bash scripts/isolated.sh RU-13 <新批號> bash tests/ru13/check.sh <Corgi 路徑> <Gateway 完整提交>` 五項通過。名片、Retry-After、探索、成果原件、失聯建案及送件各一次。該提交 SDK 與標籤只差 README |
| A14～A17 | tests/corgi 與 runner，含併發建案、暫停後查件與取消、驗證失敗保留完成狀態、三管道切換與送件後回呼 |
| A18～A20 | tests/observe、internal/telemetry、tests/corgi、tests/rudytest 及外部模組，核對缺值、幣別、去敏與故障重播 |
| A21 | `bash tests/candidate/check.sh <候選完整提交> https://proxy.golang.org v1.0.0-rc.1`。Go 1.26.0、1.27.5 均通過外部下載、範例、單管道相依及空快取 vendor 離線建置，校驗值相同。版號只在暫存裸庫模擬。兩支腳本都拒絕 rc.0、rc.01、缺號及尾綴雜字 |
| A22 | 按 [Gateway 腳本](../../../tests/gateway/README.md)使用 RU-20 專屬批號，Go 1.26.12。PostgreSQL、Redis 與兩個 Gateway 程序配合合成 Outbound Agent，23 項全過。唯讀零任務、併發只建一案、失聯不重送、停止與釋放分開核對，另驗拒權與回條。已核對掛載與回收，剩餘容器 0 |
| A25 | tests/upgrade 12 項通過，含單一專案失敗、隔離、替換、校驗、未驗、逾時及中斷。實際升級見下表 |
| A28 | tests/api 的 API、差異、JSON 與可比較性四項通過。核對三管道、錯誤、設定、發布、升級、離線與故障排除文件及本地連結 |

## 消費端回歸

[A23、A26、A27](../../requirements/acceptance.md) 使用 `rudy-upgrade inventory` 和 `prepare`，以 Go 1.27.5 從指定提交複製。將封裝預演的 `mod/cache/download` 設為第一個 file 模組代理，其餘相依由公開代理取得。只有 Rudy 候選模組不查公開校驗服務，以兩次預演的校驗值及來源提交核對。未使用 Rudy 或 Corgi 的 replace。

| 產品及批次基準 | v0.2.0 → v1.0.0-rc.1 的回歸 |
| --- | --- |
| Whippet `4b7f7b0` | services/server 建置、vet、10 個套件競態。升級前後各用獨立 PostgreSQL 17、Flyway 與合成 Gateway 執行 `go test -race -count=1 -tags=integration -run Corgi ./internal/server/assembly`，各 26 項通過，僅略過 RF07 延遲實驗。包含重啟查回、失聯不重送、取消對帳與停止證據 |
| Airedale `b1bf90b` | services/collie 建置、vet、53 個套件競態，保留產品的 go.work。此提交仍使用原派工入口 |
| Charlotte `1be0dab` | 建置、vet、17 個套件競態。另以 Go 1.27.4、PG16 與 pgvector 空庫遷移至 V13，升級前後各通過 internal/jobs 19 項、tests/service 選測 24 項 |
| Bloodhound `321a1ac` | 原版 `sh ci/check.sh` 升級前後均通過，含整包競態及兩組各 17 個 Python 案例。另以 Go 1.26.12 在 RC 跑 `go test -count=1 -run ^TestRudy ./internal/site`，44 項全部通過，涵蓋關閉 AI、同案三管道、報告與引用、按案 MCP、撤權、重啟及結果不明 |

四案的 `prepare` 報告均為 `passed`。各案實際採用 v1.0.0-rc.1 及 Corgi v0.1.0，修補檔只含 go.mod、go.sum。Bloodhound 另有 `tests/rudy/check.sh`，原腳本只接受 v0，升級後唯一失敗為版號。僅在隔離檢查副本把該條件改為精確等於 v1.0.0-rc.1，其他檢查原樣通過。產品正式升級前須更新此檢查。

Charlotte 隨後合入 `67226fc`，在另一份隔離副本套用同一份修補檔，核對候選校驗值。Go 1.27.5 建置、vet、整包競態通過。Go 1.27.4 重建執行檔及 PG16 空庫，internal/jobs 19 項、tests/service 26 項通過。服務選測涵蓋分析、附件辨識、故障定位及交接復原，新增兩項確實執行。

| Charlotte 補查 | 實際驗證 |
| --- | --- |
| internal/analysis 的 TestDirectResultLookup | 13 個子案例通過。unavailable 回 HTTP 503，POST 1、GET 1，回報失敗。以暫時 overlay 將這次的 MaxReadRetries 從 0 改回預設，GET 變 3 次，原測試如預期失敗。移除覆寫複驗通過 |
| tests/service 的 TestDirectResultLookup | POST 1、GET 1，取得成果並完成 |
| tests/service 的 TestDirectResultRevoked | POST 1、GET 0，撤權後未採用成果 |

Airedale `bb64b7c` 已將 Corgi 正式派工切到 Rudy。另取該提交套用升級修補檔，核對版本與校驗值。首次關閉 go.work，三個本地模組缺少 ziphash，改用隔離副本內的 go.work 後模組校驗、建置、vet 與 53 個套件競態通過。另逐項執行 integration/corgi、agent、agentadmin、verificationagent/remote 四個內部套件，53 項通過。TestCancelInterruptedBeforeDial 和 TestDispatchRollbackAndGrant 均執行 rudy、legacy 兩組，另驗回退後沿用原紀錄、逐次撤權、查回及停止證據。一般環境略過的 TestAdminPG 以 PostgreSQL 16.11 空庫及 Flyway V1 補驗，含 Corgi_trial_recovery，通過。

四案各自保有合併與部署決定權。正式導入按[原驗收標準](../p7.md#ru-25-結果)核對 Bloodhound 與 Whippet 的 main 及正常入口。Whippet 的派工、重啟與取消對帳覆蓋長任務。

## 未驗與清理

未執行 A24 的付費模型與第三方 Agent、Linux amd64、產品實站、瀏覽器、映像與部署、各產品直接連真實 Gateway 的 RC 驗收。Whippet Worker adapter、MCP 選測與 Airedale 前端 make verify 未重跑。

專屬容器已移除。清除本次測試副本、Go 與 Maven 快取、建置產物和資料庫。保留 `~/workspace/tests/rudy/RU-29/KEEP.md` 所列驗收紀錄供 PM 核對。獨立驗收後，候選工作樹、分支與對話已由 PM 移除。PM 的重跑日誌在 `~/workspace/tests/rudy/RU-29-pm`。
