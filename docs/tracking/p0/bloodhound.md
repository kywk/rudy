# RU-04　Bloodhound 切換前基準

2026-12-23，消費端驗證。以 [RU-01](baseline.md) 的 Bloodhound `bf2bea4aa57f9c26f87d811285bca297b2f673c0` 重播，macOS arm64、Go 1.26.12 與 1.27.4、MCP Go SDK v1.9.1。**14 項原有測試與 2 項合成補測全部通過**，以頂層測試計。這是 A02、A10、A23 切換前對照。未接入 Rudy、真實 Gateway 或付費模型。

## 重播

在 Rudy 的隔離工作樹根目錄執行。最後一個參數指向含指定提交的 Bloodhound 儲存庫。重播時選新批號，保留相同工具鏈。

```sh
PATH="$HOME/go/pkg/mod/golang.org/toolchain@v0.0.1-go1.26.12.darwin-arm64/bin:$PATH" \
  bash scripts/isolated.sh RU-04 go126-1223 env GOFLAGS=-race bash tests/p0/bloodhound/replay.sh \
  "$HOME/kywk/project/bloodhound"
```

[腳本](../../../tests/p0/bloodhound/replay.sh)以 `git archive` 匯出指定提交，僅在副本內加入[混用與停用測試](../../../tests/p0/bloodhound/testdata/rudy_test.go)，以 `go test -mod=readonly -count=1 -v -run … ./internal/ai ./internal/site` 執行。副本、測資與快取均在 `~/workspace/tests/rudy/RU-04/<批號>/`，交整合者統一清理。未變更 Bloodhound 工作樹。

## 正常入口與送件數

沿用 `internal/site/server_test.go` 的 `fixture`、`change`、`answer` 與 `fixtures/go-demo/catalog.json`，透過 `POST /api/reports` 送出同一筆合成變更，再以原讀者 `GET /api/reports/{id}` 查回。下表是 `TestRudyModes` 各次對外請求增量，不含站內 API。四次報告的受影響數均為 4。

| 選定管道 | 模型 POST | A2A POST | Corgi GET 探索 | Corgi POST | 狀態及引用 |
| --- | ---: | ---: | ---: | ---: | --- |
| off | 0 | 0 | 0 | 0 | off，保留報告 |
| llm | 1 | 0 | 0 | 0 | ready，e1 |
| a2a | 0 | 1 | 0 | 0 | ready，e1 |
| corgi | 0 | 0 | 1 | 1 | ready，e1，未附回條 |

模型用 `/v1/chat/completions`，外部 A2A 用 `/message:send`，Corgi 查 `/v1/projects/demo/agents/review` 後往同路徑下的 `/http/v1/message:send` 送件。另以 `TestMultiFieldHTTPAndSAP` 核對未設定任何 AI 時能正常分析。單獨啟用直連模型或外部 A2A 不需 Corgi。`TestDirectAndCorgi` 中無效引用與拒件各送一次，分別得到 `invalid`、`rejected`，都未採用答案。

## 權限、接續與未知受理

| 證據（測試名稱省略 Test） | 實測結果 |
| --- | --- |
| OutboundA2AAndScopedMCP | `/mcp/demo` 只在該案執行中以正確授權讀得 e1。錯誤授權及完工後均無法取得證據 |
| SiteAuthorizationAndRevocation、ConditionalReportAlwaysRechecksEvidence | 非原讀者、跨案或證據失效回 404。條件式讀取仍重驗，失權時不回 304 或 ETag |
| RudyRevokeInFlight | A2A 送件 1 次。管理者在回覆前停用來源，結果為 `restricted`，未寫入判讀 |
| SaveBeforePollingAndResume、RestartDoesNotResubmit | 前者送 1 次、存 ID 1 次、查件共 3 次。後者用已保存的兩筆 running 紀錄重建 Server，已知 ID 僅查 `/tasks/known` 得 ready，無 ID 得 uncertain，合計 0 次 POST |
| NoReplayOrLeak | 重新導向、斷線、503、超量回應、存檔失敗、403、取消等待各只有 1 次請求，錯誤未洩漏測試憑證 |
| CorgiDiscoveryAndTask、CorgiRejectsUntrustedDiscovery | 探測、新送、接續共探索 3 次、派工 1 次。暫停、錯誤別名、越界或不相容契約均在送件前拒絕 |
| CorgiLostReply | 回覆遺失各送 1 次。found 查回 1 次，先存 ID 再查完整任務。unknown 與缺少擴充回應各查回 1 次，名片簽章錯誤查回 0 次，後三者均為未確認，無重派 |

## 給 RU-21 的切換條件

- `internal/site/config.go` 保留端點授權，`jobs.go` 保留工作紀錄、送件前與採用前的讀權重驗及引用檢查。`internal/ai/` 為通訊替換點。MCP 取證留在產品。
- `TestSettingsAllowlistAndAdminProbe`、`TestChatAndProbe` 顯示舊模型連線測試會做一次推論，加上正式送件共兩次 POST。Rudy 的連線檢查必須零推論，舊行為只可對應明確試跑。`TestAgentProbeAndImmediateReply` 的直連探測只讀任務清單。
- 舊版 Corgi 成功測資未附執行回條。切換時補有效回條及受信任名片，另以缺漏或無效回條驗證保留完成事實、拒絕採用、禁止重派，不能降低預設要求。
- 導入 Rudy 前先將原模組及建置環境從 Go 1.25 下限升到至少 Go 1.26。切換前逐案區分 queued、持有 task ID、無 ID 的 running 及待對帳的 uncertain。舊版 `running` 無 ID 重啟後直接標記未確認，與同一次送件遺失回覆時的 Corgi 查回不同。原紀錄無獨立來源版本欄位，無法核對原目標時須留待舊版追蹤或人工對帳。改綁 Gateway、新舊版對照與正式在途盤點仍待 P6。
