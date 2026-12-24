// Package rudy 定義模型與 Agent 共用的消費端契約，提供來源設定驗證與憑證解析器。
// 套件內部支援 HTTP 傳輸、操作期限、唯讀重試與錯誤分類。
// 模型呼叫見 model 套件，外部 Agent 見 agent 套件，Corgi 專案與探索見 corgi 套件。
// 觀測見 observe 套件，消費端測試用的模擬服務見 rudytest 套件。
// 目前尚未提供 Corgi 任務操作、統一 Runner 或結果驗證的實作。
package rudy
