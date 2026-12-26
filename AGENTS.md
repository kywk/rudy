# Rudy 開發規範

使用繁體中文與台灣用語。Rudy 是嵌入消費端的 Go 函式庫。選路、授權、備援與任務保存由消費端負責。推論與派工不自動重送，Corgi 專屬操作使用官方 Go SDK。

- 改行為時，從[產品規格](docs/requirements/spec.md)查相關契約和[驗收案例](docs/requirements/acceptance.md)。公開介面及保存格式遵守[相容範圍](docs/release.md#相容範圍)。
- 改套件或相依時，查[架構](docs/architecture/overview.md)、[檔案歸屬](.agent-rules/project-structure.md)與[技術規範](.agent-rules/tech-stack.md)。受版控的文件與程式碼只保留 Rudy、Corgi 及虛構的消費情境。
- 接手發布或多人分工時，查[交接](docs/tracking/handoff/start.md)、[任務卡](docs/tracking/tasks.md)與[追蹤規範](.agent-rules/tracking.md)。
- 本機操作、消費端派工或升級前，若有 `local/README.md`，先查閱並在核對後更新。實際消費端資訊只放在 Git 忽略的 `local/`，不得強制加入或對外發布。

## 工作環境

- 遵循 `~/.agents/rules/personal.md`（若存在）。偵測到 `HERDR_ENV=1`、`HC_TERMINAL_ID` 或涉及 Herdr 時載入 `herdr-workflow`。
- 核對實體路徑、分支、工作樹、基準與未提交變更。保留他人修改。跨庫先讀該庫 AGENTS.md。有 `.codegraph/` 時先用 CodeGraph 查程式，否則略過，不自行建索引。
- 依[驗證規範](.agent-rules/verification.md)在 `~/workspace/` 隔離測試與所有產物，使用合成資料。交付時列出驗證、未驗風險及清理結果。維持 Maestral 與 Dropbox 原狀。
- 提交、推送、標記、發布、部署與付費推論須有相應授權。每次提交前載入 `smart-commit`，只暫存本次範圍。
