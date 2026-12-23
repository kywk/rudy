# Q1～Q48 決策追蹤

七輪訪談均已確認。每列記錄決策摘要、主要契約、負責落地或接手的[任務卡](../tracking/tasks.md)與[驗收案例](acceptance.md)。決策已定案不代表程式已完成。Q48 的文件由本次設計交接交付，RU-01 為第一張接手卡。

## 產品定位

| 題號 | 已確認決策 | 依據 | 任務 | 驗收 |
| --- | --- | --- | --- | --- |
| Q1 | Rudy 隨消費端建置，各產品自行升級與部署。 | [發布](../release.md) | [RU-01](../tracking/tasks.md#ru-01-基準與專案初始化)、[RU-06](../tracking/tasks.md#ru-06-來源憑證與傳輸)、[RU-22](../tracking/tasks.md#ru-22-v010-交付審查) | A01、A02、A21 |
| Q2 | 無 Corgi 可直連。只啟用選定管道，全關時保留非 AI 功能。 | [產品](spec.md) | [RU-06](../tracking/tasks.md#ru-06-來源憑證與傳輸)、[RU-19](../tracking/tasks.md#ru-19-組裝首個整合候選版)、[RU-21](../tracking/tasks.md#ru-21-bloodhound-首案導入與退役) | A02、A23 |
| Q3 | 消費端選擇來源、授權與備援，Rudy 只執行選定的呼叫。 | [產品](spec.md) | [RU-05](../tracking/tasks.md#ru-05-固定公開契約與套件依賴)、[RU-11](../tracking/tasks.md#ru-11-agent-任務生命週期)、[RU-16](../tracking/tasks.md#ru-16-統一-run-與結構化資料) | A02、A10、A17 |
| Q4 | Rudy 與 Corgi 獨立發版，受管 Agent 透過官方 SDK 存取。 | [Corgi](../corgi-integration.md) | [RU-03](../tracking/tasks.md#ru-03-核對-corgi-上游能力)、[RU-13](../tracking/tasks.md#ru-13-補齊並固定-corgi-官方-sdk) | A13、A21 |
| Q5 | 第一版提供 Go，保留 Whippet 既有 TypeScript 執行環境。 | [計畫](../tracking/implementation-plan.md) | [RU-01](../tracking/tasks.md#ru-01-基準與專案初始化)、[RU-25](../tracking/tasks.md#ru-25-第二個正式導入與產品驗收) | A01、A26 |
| Q6 | 支援模型、外部 A2A、Corgi。暫緩 MCP、Bridge 領件與 CLI，排除產品編排。 | [產品](spec.md) | [RU-08](../tracking/tasks.md#ru-08-兩種模型協定與連線管理)、[RU-10](../tracking/tasks.md#ru-10-外部-a2a-與名片核對)、[RU-15](../tracking/tasks.md#ru-15-受管任務回條及停止證據)、[RU-16](../tracking/tasks.md#ru-16-統一-run-與結構化資料) | A07、A09、A12、A17 |

## 呼叫介面與設定

| 題號 | 已確認決策 | 依據 | 任務 | 驗收 |
| --- | --- | --- | --- | --- |
| Q7 | 提供 Run 及模型與 Agent 專用介面。 | [呼叫](../consumer-contract.md) | [RU-05](../tracking/tasks.md#ru-05-固定公開契約與套件依賴)、[RU-16](../tracking/tasks.md#ru-16-統一-run-與結構化資料) | A01、A17 |
| Q8 | 共用來源設定與驗證，消費端決定載入和保存方式。 | [呼叫](../consumer-contract.md) | [RU-05](../tracking/tasks.md#ru-05-固定公開契約與套件依賴)、[RU-06](../tracking/tasks.md#ru-06-來源憑證與傳輸) | A03 |
| Q9 | 按需取得憑證，支援環境變數、記憶體與自訂解析器。 | [呼叫](../consumer-contract.md) | [RU-06](../tracking/tasks.md#ru-06-來源憑證與傳輸) | A03 |
| Q10 | 依能力提供設定驗證、連線檢查、探索、能力查詢及試跑，檢查不推論。 | [呼叫](../consumer-contract.md) | [RU-08](../tracking/tasks.md#ru-08-兩種模型協定與連線管理)、[RU-10](../tracking/tasks.md#ru-10-外部-a2a-與名片核對)、[RU-14](../tracking/tasks.md#ru-14-專案子專案與探索)、[RU-16](../tracking/tasks.md#ru-16-統一-run-與結構化資料) | A03、A14 |
| Q11 | Rudy 僅處理模型單輪及工具格式，工具執行和下一輪由消費端控制。 | [呼叫](../consumer-contract.md) | [RU-09](../tracking/tasks.md#ru-09-模型串流與工具呼叫) | A08 |
| Q12 | 消費端保存任務，Rudy 提供可中斷及恢復的操作。 | [呼叫](../consumer-contract.md) | [RU-11](../tracking/tasks.md#ru-11-agent-任務生命週期)、[RU-21](../tracking/tasks.md#ru-21-bloodhound-首案導入與退役) | A10、A23 |
| Q13 | 區分七種呼叫狀態，結果不明先查回，不自動重派。 | [呼叫](../consumer-contract.md) | [RU-05](../tracking/tasks.md#ru-05-固定公開契約與套件依賴)、[RU-07](../tracking/tasks.md#ru-07-期限重試與錯誤對應)、[RU-11](../tracking/tasks.md#ru-11-agent-任務生命週期) | A05、A06、A10 |

## 資料與生命週期

| 題號 | 已確認決策 | 依據 | 任務 | 驗收 |
| --- | --- | --- | --- | --- |
| Q14 | Run 預設等最終結果，先回呼保存任務編號，另提供 Send。 | [呼叫](../consumer-contract.md) | [RU-11](../tracking/tasks.md#ru-11-agent-任務生命週期)、[RU-16](../tracking/tasks.md#ru-16-統一-run-與結構化資料) | A10、A17 |
| Q15 | 共用輸入輸出，按來源能力選用欄位，必要能力缺失須報錯。 | [呼叫](../consumer-contract.md) | [RU-05](../tracking/tasks.md#ru-05-固定公開契約與套件依賴)、[RU-08](../tracking/tasks.md#ru-08-兩種模型協定與連線管理)、[RU-16](../tracking/tasks.md#ru-16-統一-run-與結構化資料) | A07、A17 |
| Q16 | 支援 JSON 解析與 Schema 驗證，業務核對留給產品，不自動再推論。 | [呼叫](../consumer-contract.md) | [RU-16](../tracking/tasks.md#ru-16-統一-run-與結構化資料)、[RU-21](../tracking/tasks.md#ru-21-bloodhound-首案導入與退役) | A17、A23 |
| Q17 | 支援模型文字與工具串流、A2A SSE、Corgi 串流及非串流來源。 | [呼叫](../consumer-contract.md) | [RU-09](../tracking/tasks.md#ru-09-模型串流與工具呼叫)、[RU-12](../tracking/tasks.md#ru-12-agent-事件與中斷恢復)、[RU-15](../tracking/tasks.md#ru-15-受管任務回條及停止證據) | A08、A12 |
| Q18 | 區分中斷等待、要求取消、任務取消、程序停止及資源回收。 | [呼叫](../consumer-contract.md) | [RU-11](../tracking/tasks.md#ru-11-agent-任務生命週期)、[RU-15](../tracking/tasks.md#ru-15-受管任務回條及停止證據)、[RU-20](../tracking/tasks.md#ru-20-隔離真實-gateway-驗收) | A11、A22 |
| Q19 | 任務綁定原來源版本與目標，恢復時核對目前授權，不保存明文憑證。 | [呼叫](../consumer-contract.md) | [RU-11](../tracking/tasks.md#ru-11-agent-任務生命週期)、[RU-14](../tracking/tasks.md#ru-14-專案子專案與探索)、[RU-15](../tracking/tasks.md#ru-15-受管任務回條及停止證據) | A10、A15 |
| Q20 | 直連 Agent 採 A2A 1.0 HTTP+JSON 與 JSON-RPC，不預設相容舊 Bridge。 | [呼叫](../consumer-contract.md) | [RU-10](../tracking/tasks.md#ru-10-外部-a2a-與名片核對) | A09 |

## Corgi 與執行治理

| 題號 | 已確認決策 | 依據 | 任務 | 驗收 |
| --- | --- | --- | --- | --- |
| Q21 | 支援既有 Project 與明確建立 Subproject，核對、防重及查回。 | [Corgi](../corgi-integration.md) | [RU-14](../tracking/tasks.md#ru-14-專案子專案與探索)、[RU-20](../tracking/tasks.md#ru-20-隔離真實-gateway-驗收) | A14、A22 |
| Q22 | 統一探索、分頁、快取隔離與可用性核對，暫停時仍可依權限查舊任務。 | [Corgi](../corgi-integration.md) | [RU-14](../tracking/tasks.md#ru-14-專案子專案與探索)、[RU-15](../tracking/tasks.md#ru-15-受管任務回條及停止證據) | A10、A15 |
| Q23 | 按來源驗證名片與目的地，信任範圍由消費端核准。 | [呼叫](../consumer-contract.md) | [RU-10](../tracking/tasks.md#ru-10-外部-a2a-與名片核對)、[RU-14](../tracking/tasks.md#ru-14-專案子專案與探索) | A09、A15 |
| Q24 | 任務完成及成果驗證分開記錄，驗證失敗不重派。 | [呼叫](../consumer-contract.md) | [RU-15](../tracking/tasks.md#ru-15-受管任務回條及停止證據)、[RU-16](../tracking/tasks.md#ru-16-統一-run-與結構化資料) | A16 |
| Q25 | 回條支援 `required`、`if_present`、`disabled`。Corgi 預設強制，外部依提供情況，模型不適用。 | [呼叫](../consumer-contract.md) | [RU-15](../tracking/tasks.md#ru-15-受管任務回條及停止證據)、[RU-16](../tracking/tasks.md#ru-16-統一-run-與結構化資料)、[RU-21](../tracking/tasks.md#ru-21-bloodhound-首案導入與退役) | A16、A23 |
| Q26 | 統一用量與成本，分開來源回報、估算及未知，費率與預算由產品決定。 | [呼叫](../consumer-contract.md) | [RU-15](../tracking/tasks.md#ru-15-受管任務回條及停止證據)、[RU-17](../tracking/tasks.md#ru-17-用量與觀測) | A18 |
| Q27 | 通用缺口先回 Corgi 補契約與 SDK，再固定版本整合。 | [Corgi](../corgi-integration.md) | [RU-03](../tracking/tasks.md#ru-03-核對-corgi-上游能力)、[RU-13](../tracking/tasks.md#ru-13-補齊並固定-corgi-官方-sdk) | A13 |

## 連線與維運

| 題號 | 已確認決策 | 依據 | 任務 | 驗收 |
| --- | --- | --- | --- | --- |
| Q28 | 內網、本機及內網 HTTP 須明確核准，連線時檢查目的地，拒絕未核准轉址和特殊位址。 | [維運](../operations.md) | [RU-06](../tracking/tasks.md#ru-06-來源憑證與傳輸) | A04 |
| Q29 | 支援 CA、mTLS、代理、標頭、企業 API Key 及自訂傳輸。 | [維運](../operations.md) | [RU-06](../tracking/tasks.md#ru-06-來源憑證與傳輸) | A04 |
| Q30 | 區分五項逾時、消費端等待與遠端期限，較短的 context 優先。 | [維運](../operations.md) | [RU-07](../tracking/tasks.md#ru-07-期限重試與錯誤對應)、[RU-11](../tracking/tasks.md#ru-11-agent-任務生命週期) | A05、A11 |
| Q31 | 唯讀暫時錯誤預設至多額外重試兩次，寫入不盲目重送。 | [維運](../operations.md) | [RU-07](../tracking/tasks.md#ru-07-期限重試與錯誤對應)、[RU-14](../tracking/tasks.md#ru-14-專案子專案與探索) | A05、A14 |
| Q32 | 提供 13 類程式可辨識的錯誤，與任務狀態分開。 | [維運](../operations.md) | [RU-05](../tracking/tasks.md#ru-05-固定公開契約與套件依賴)、[RU-07](../tracking/tasks.md#ru-07-期限重試與錯誤對應) | A06 |
| Q33 | 診斷排除機密、提示詞、輸入輸出、附件與原始本文。 | [維運](../operations.md) | [RU-17](../tracking/tasks.md#ru-17-用量與觀測) | A19 |
| Q34 | 提供共用觀測介面，可接 slog、OpenTelemetry、自訂或停用。 | [維運](../operations.md) | [RU-17](../tracking/tasks.md#ru-17-用量與觀測) | A19 |

## 模組與發布

| 題號 | 已確認決策 | 依據 | 任務 | 驗收 |
| --- | --- | --- | --- | --- |
| Q35 | 單一 Go Module，根套件與進階套件共同發版。 | [發布](../release.md) | [RU-01](../tracking/tasks.md#ru-01-基準與專案初始化)、[RU-05](../tracking/tasks.md#ru-05-固定公開契約與套件依賴)、[RU-19](../tracking/tasks.md#ru-19-組裝首個整合候選版) | A01、A21 |
| Q36 | Go 1.26 為最低版本，與主要開發版本分別驗證。2026-12-23 依開工後指示調整，影響見發布說明。 | [發布](../release.md) | [RU-02](../tracking/tasks.md#ru-02-工具鏈與第三方相依驗證)、[RU-19](../tracking/tasks.md#ru-19-組裝首個整合候選版) | A01 |
| Q37 | 標準函式庫與成熟實作優先，公開介面以 Rudy 型別為主。 | [發布](../release.md) | [RU-02](../tracking/tasks.md#ru-02-工具鏈與第三方相依驗證)、[RU-05](../tracking/tasks.md#ru-05-固定公開契約與套件依賴)、[RU-13](../tracking/tasks.md#ru-13-補齊並固定-corgi-官方-sdk)、[RU-16](../tracking/tasks.md#ru-16-統一-run-與結構化資料) | A01、A13、A17 |
| Q38 | 獨立儲存庫 `github.com/kywk/rudy`，支援鏡像、Proxy 與離線封裝。 | [發布](../release.md) | [RU-01](../tracking/tasks.md#ru-01-基準與專案初始化)、[RU-19](../tracking/tasks.md#ru-19-組裝首個整合候選版)、[RU-22](../tracking/tasks.md#ru-22-v010-交付審查) | A01、A21 |
| Q39 | 採語意化版本，v0 可調整，v1 起維持相容，每版附相依與升級說明。 | [發布](../release.md) | [RU-22](../tracking/tasks.md#ru-22-v010-交付審查)、[RU-24](../tracking/tasks.md#ru-24-發布流程與維護交接)、[RU-27](../tracking/tasks.md#ru-27-v100-相容性審查) | A21、A28 |
| Q40 | 維護工具批次盤點、比較、升級與驗證，預設不合併、不部署。 | [發布](../release.md) | [RU-23](../tracking/tasks.md#ru-23-批次升級工具)、[RU-26](../tracking/tasks.md#ru-26-跨專案批次升級演練) | A25、A27 |
| Q41 | 提供可重用模擬服務、故障與契約測試，實機驗證另行啟用。 | [發布](../release.md) | [RU-18](../tracking/tasks.md#ru-18-共用測試工具與故障案例)、[RU-19](../tracking/tasks.md#ru-19-組裝首個整合候選版)、[RU-20](../tracking/tasks.md#ru-20-隔離真實-gateway-驗收) | A20、A22、A24 |

## 交付與導入

| 題號 | 已確認決策 | 依據 | 任務 | 驗收 |
| --- | --- | --- | --- | --- |
| Q42 | 分 P0～P7，P5 出候選、P6 交付 v0.1.0、P7 交付維護工具。 | [計畫](../tracking/implementation-plan.md) | [RU-19](../tracking/tasks.md#ru-19-組裝首個整合候選版)、[RU-22](../tracking/tasks.md#ru-22-v010-交付審查)、[RU-24](../tracking/tasks.md#ru-24-發布流程與維護交接) | A20、A21、A22、A23、A25 |
| Q43 | Bloodhound 首案，Charlotte、Pointer 可提前，Collie 分段、Whippet 先 Go Server。 | [計畫](../tracking/implementation-plan.md) | [RU-04](../tracking/tasks.md#ru-04-建立-bloodhound-行為基準)、[RU-21](../tracking/tasks.md#ru-21-bloodhound-首案導入與退役)、[RU-25](../tracking/tasks.md#ru-25-第二個正式導入與產品驗收) | A23、A26 |
| Q44 | 可同步修正 Corgi 通用缺口，核對三語 SDK、範例、文件與測試。 | [計畫](../tracking/implementation-plan.md) | [RU-03](../tracking/tasks.md#ru-03-核對-corgi-上游能力)、[RU-13](../tracking/tasks.md#ru-13-補齊並固定-corgi-官方-sdk)、[RU-20](../tracking/tasks.md#ru-20-隔離真實-gateway-驗收) | A13、A22 |
| Q45 | 先盤點在途任務，各管道等效驗收後移除被替代的通訊程式。 | [計畫](../tracking/implementation-plan.md) | [RU-04](../tracking/tasks.md#ru-04-建立-bloodhound-行為基準)、[RU-21](../tracking/tasks.md#ru-21-bloodhound-首案導入與退役)、[RU-25](../tracking/tasks.md#ru-25-第二個正式導入與產品驗收) | A10、A23、A26 |
| Q46 | `v0.1.0` 必驗三管道、乾淨建置、Bloodhound 及隔離真實 Corgi。付費模型、真實第三方 Agent 選驗。 | [驗收](acceptance.md) | [RU-19](../tracking/tasks.md#ru-19-組裝首個整合候選版)、[RU-20](../tracking/tasks.md#ru-20-隔離真實-gateway-驗收)、[RU-21](../tracking/tasks.md#ru-21-bloodhound-首案導入與退役)、[RU-22](../tracking/tasks.md#ru-22-v010-交付審查) | A01～A23、A24 |
| Q47 | `v1.0.0` 至少兩個正式消費端，含複雜非同步任務、批次演練、穩定契約與完整文件。 | [驗收](acceptance.md) | [RU-24](../tracking/tasks.md#ru-24-發布流程與維護交接)、[RU-25](../tracking/tasks.md#ru-25-第二個正式導入與產品驗收)、[RU-26](../tracking/tasks.md#ru-26-跨專案批次升級演練)、[RU-27](../tracking/tasks.md#ru-27-v100-相容性審查) | A25、A26、A27、A28 |
| Q48 | 先完成規格、決策、架構、派工、驗收與 PM 交接，再進入 P0。 | [交接](../tracking/handoff/start.md) | [RU-01](../tracking/tasks.md#ru-01-基準與專案初始化) | A00 |
