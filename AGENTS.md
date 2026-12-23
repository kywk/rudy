# Rudy 開發規範

採用繁體中文與台灣用語。Rudy 是消費端共用的 Go 函式庫。先讀[開工交接](docs/tracking/handoff/start.md)、[產品規格](docs/requirements/spec.md)、[架構](docs/architecture/overview.md)及當次[任務卡](docs/tracking/tasks.md)。

## 開工前

- 讀取 `~/.agents/rules/personal.md`（若存在）。偵測到 `HERDR_ENV=1`、`HC_TERMINAL_ID` 或任務涉及 Herdr 時載入 `herdr-workflow`，依指引處理派工。
- 每個儲存庫分別檢查根目錄。已有 `.codegraph/` 時，查找程式先用 CodeGraph。沒有索引就略過，不自行建立。
- 核對實體路徑、分支、工作樹、基準及未提交修改。跨庫工作先讀該庫的 AGENTS.md。保留其他人的變更。未初始化的目錄記為未初始化，不假設已有分支或遠端。

## 工作方式

| 工作 | 依據 |
| --- | --- |
| 工具鏈、SDK、相依套件 | [技術規範](.agent-rules/tech-stack.md) |
| 檔案歸屬與跨庫責任 | [專案結構](.agent-rules/project-structure.md) |
| 派工、共用檔案、交接 | [追蹤規範](.agent-rules/tracking.md) |
| 隔離環境、驗收與清理 | [驗證規範](.agent-rules/verification.md) |

- 選路、授權、備援、業務驗證與任務持久化由消費端負責。未使用的管道不得阻礙獨立部署。結果不明先查回，禁止自動重送推論或重新派工。
- Corgi 專屬能力使用官方 Go SDK。跨庫調整僅涵蓋已確認的通用缺口與首案導入，依[分批計畫](docs/tracking/implementation-plan.md)核對範圍。文件定案不代表已授權推送、對外發布、付費推論或部署。
- 一般驗證使用合成資料。測試環境、建置產物、快取、日誌及 Docker 暫存資料都放在執行主機的 `~/workspace/`。不更動 Maestral 或 Dropbox 的運作狀態與設定。
- 取得提交授權後，主代理及子代理每次建立 Git commit 前均須載入並遵循 `smart-commit`，只暫存本次範圍。交付時列出實際驗證、未驗風險與清理結果。
