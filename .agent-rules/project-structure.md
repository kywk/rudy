# 檔案歸屬

套件職責見[模組與套件](../docs/release.md#模組與套件)，依賴方向見[設計](../docs/architecture/design.md#套件與依賴方向)。

- 多人分工時，由整合者維護根套件、`go.mod`、`go.sum`、共用文件與任務表。各管道維護對應的協定轉換、測試與範例。
- 單元測試放在套件旁，跨套件黑箱驗收放在 `tests/`，外部可重用的模擬服務放在 `rudytest/`。批次升級工具位於 `cmd/rudy-upgrade/` 與 `internal/upgrade/`。
- 管道共用的協定邏輯放在 `internal/a2a`，期限、重試與輪詢放在 `internal/retry`，不在各管道另寫一份。
- Corgi 通用缺口依[上游整合決策](../docs/adr/0003-corgi-sdk.md)處理。消費端的專案名稱、提示詞、角色路由、資料庫結構、部署與驗收明細留在各自的儲存庫。
