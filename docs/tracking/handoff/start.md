# Rudy 發布交接

目前穩定版為 [v0.2.0](../v1/v0.2.0.md)。[v1.0.0-rc.1](../v1/rc1.md) 已於 2026-12-25 發布，提交為 `746cba8b0cd598c185b55aaca5a70071a7ea7ba4`。正式版 `v1.0.0` 尚未發布。

## 下一步

核對系統整合測試（SIT）結果與[驗收矩陣](../../requirements/acceptance.md)。若需修改候選內容，另立候選版並重驗受影響案例，不移動既有標籤。驗收範圍、未驗項目與保留證據見 [RU-29](../v1/rc1.md)。

## 待使用者決定

- 候選版之後的效能、診斷與連線改善尚未發布，內容見[變更紀錄](../../../CHANGELOG.md#未發布)。納入 `v1.0.0` 前須另立候選版，並重驗真實 Gateway。
- SIT 通過後，是否依[發布流程](../../maintenance.md#發布版本)發布 `v1.0.0`。
- Corgi Go SDK 目前固定為 `github.com/kywk/corgi/sdks/go` v0.1.0。依[上游相容承諾](../v1/rc1.md#上游承諾與審查處置)先維持 v0.1.x，SDK v1 另案決定。

[開發規範](../../../AGENTS.md) · [任務卡](../tasks.md) · [歷版校驗值](../../maintenance.md#已發布版本) · [真實 Gateway 驗收](../../../tests/gateway/README.md)
