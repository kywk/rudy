# Rudy 開發規範

使用繁體中文與台灣用語。Rudy 是嵌入消費端的 Go 函式庫。選路、授權、備援與任務保存由消費端負責。推論與派工至多送出一次，Corgi 專屬操作使用官方 Go SDK。

## 依工作查閱

- **改行為**　先查[設計](docs/architecture/design.md)中該管道的規則與[驗收案例](docs/requirements/acceptance.md)，同一次變更一起更新。產品邊界見[規格](docs/requirements/spec.md)。
- **改公開介面或保存格式**　遵守[相容範圍](docs/release.md#相容範圍)，由 `tests/api` 核對。
- **改套件或相依**　見[套件與依賴方向](docs/architecture/design.md#套件與依賴方向)、[檔案歸屬](.agent-rules/project-structure.md)與[技術規範](.agent-rules/tech-stack.md)。
- **執行測試**　見[驗證規範](.agent-rules/verification.md)。
- **發布**　見[交接](docs/tracking/handoff/start.md)與[維護手冊](docs/maintenance.md#發布版本)。多人分工另見[追蹤規範](.agent-rules/tracking.md)。
- **本機操作、消費端派工或升級**　若有 `local/README.md`，先查閱並在核對後更新。

`docs/tracking/` 是歷次驗收紀錄，現行規則以 `docs/architecture/` 為準。

## 界線

- 受版控的內容只使用 Rudy、Corgi 及虛構的消費情境。實際消費端資訊只放在 Git 忽略的 `local/`，不得強制加入或對外發布。
- 測試與所有產物放在 `~/workspace/`，使用合成資料。維持 Maestral 與 Dropbox 原狀。
- 保留他人的未提交修改。跨庫先讀該庫的 AGENTS.md。
- 提交、推送、標記、發布、部署與付費推論須有相應授權。提交前載入 `smart-commit`，只暫存本次範圍。
- 遵循 `~/.agents/rules/personal.md`（若存在）。
- 交付時列出驗證結果、未驗風險與清理結果。
