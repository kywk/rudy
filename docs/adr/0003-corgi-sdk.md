# 透過 Corgi 官方 SDK 整合

Rudy 與 Corgi 各自維護版本及發布週期。Rudy 使用 Corgi 官方 Go SDK 存取受管 Agent，讓 Corgi 專屬契約由上游統一維護。若消費端共同需要的 Corgi 能力未涵蓋在 SDK 中，優先在 Corgi 補強，避免多份實作隨版本分歧。

例如，消費端需要讀取發布狀態、驗證 Agent 名片，以及取得回條驗證所需的原始輸出位元組。遇到此類缺口，先在上游補齊契約、SDK 與測試，發布或固定 SDK 版本後，再由 Rudy 整合驗收。Rudy 不另寫一套 Corgi HTTP 用戶端，也不長期依賴攔截 SDK 的 HTTP 回應。
