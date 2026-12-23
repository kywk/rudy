# 技術規範

[主規範](../AGENTS.md) · [模組與版本政策](../docs/release.md)

## 工具鏈與依賴

- 單一 Go Module `github.com/kywk/rudy`。最低版本 Go 1.26.0，建議工具鏈 Go 1.26.12。以 `GOTOOLCHAIN=local` 在 1.26 系列及主要開發版本分別驗證，記錄實際版本。
- 優先使用標準函式庫處理 HTTP、JSON 及 TLS。OpenAI 相容端點與標準 A2A 優先評估各自的官方 SDK，JSON Schema 採成熟實作。公開型別由 Rudy 管理。候選版本及限制見 [RU-02](../docs/tracking/p0/toolchain.md)，實際匯入時再固定根模組相依。
- 驗證候選依賴的最低 Go 版本、串流中斷、原始成果保留、自訂傳輸及停用自動重送的能力。若無法滿足，列出可重現的差異與替代方案，更新受影響的版本承諾。
- Corgi 使用官方 Go SDK。確認模組路徑、實際取得方式、標籤或提交版本、校驗資訊及消費端的替換設定。確認缺口後依 [ADR-0003](../docs/adr/0003-corgi-sdk.md)回上游處理。

## 執行限制

以[連線與執行規則](../docs/operations.md)為準。自訂傳輸及底層 SDK 都需遵守端點政策、重試邊界和整體期限。OpenTelemetry、業務稽核和測試工具均可選用。一般 CI 不得向外部 AI 服務送件。
