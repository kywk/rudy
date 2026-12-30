# 驗證與收尾

[主規範](../AGENTS.md) · [驗收矩陣](../docs/requirements/acceptance.md)

## 隔離環境

工作樹放在 `~/workspace/worktrees/`，單次驗證使用 `~/workspace/tests/rudy/<卡號>/<批號>/`，不得以符號連結指回同步目錄。[scripts/isolated.sh](../scripts/isolated.sh) 會設定所有快取與暫存路徑，並停用工作區與自動換版，因此要驗證的 Go 須先放在 `PATH` 最前方，切換方式見[準備環境](../docs/maintenance.md#準備環境)。

```sh
bash scripts/isolated.sh <卡號> <批號> go test ./...
bash scripts/isolated.sh <卡號> <批號> go test -race ./...
bash scripts/isolated.sh <卡號> <批號> go vet ./...
```

Docker 的 bind mount 放在同一隔離目錄的 `docker/<服務>/`，啟動後核對掛載。跨庫測試同時遵循各庫規範。路徑條件無法滿足時先回報。

## 驗證順序

1. 先執行變更所在套件與對應的 `tests/<管道>`。
2. 交付前以[版本表](../docs/maintenance.md#準備環境)的各 Go 版本執行整包測試，另檢查競態、vet、格式、`go mod tidy -diff` 與文件連結。
3. 改動傳輸、A2A 或 Corgi 時，發布前另以[真實 Gateway](../tests/gateway/README.md)驗收。

- 同一時間只執行一份 `tests/corgi`，同時多份會耗盡本機臨時埠。其他套件可並行。
- 改動串流或 SSE 時，前後各跑一次[效能基準](../docs/architecture/design.md#效能要求)。
- 真實 Gateway、付費模型與第三方 Agent 須有相應授權。報告分列通過、失敗、受阻及未執行，不保存金鑰或業務原文。

## 清理

只清理本次建立的容器、網路、掛載、工作樹與測試目錄。模組快取為唯讀，刪除前先執行 `chmod -R u+w`。可刪但尚未清理的最小目錄留下 `DELETED_SAFE.md`，仍使用或安全性待確認時留下 `KEEP.md`。交付時列出保留原因與標記位置。
