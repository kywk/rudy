# 驗證與收尾

[主規範](../AGENTS.md) · [驗收矩陣](../docs/requirements/acceptance.md)

## 隔離環境

先在每台執行主機確認工作樹、測試副本、輸出、資料庫及掛載來源的實體路徑。測試用工作樹放在 `~/workspace/worktrees/`，單次驗證使用 `~/workspace/tests/rudy/<卡號>/<執行批號>/`。不得將指回同步目錄的符號連結當作隔離。跨庫測試同時遵循各庫規範。

在該目錄下分開設定 `TMPDIR`、`GOTMPDIR`、`GOCACHE`、`GOMODCACHE`、`GOPATH`、建置輸出、日誌、報告與測資。Docker 主機在同一隔離範圍的 `docker/<服務>/` 建立絕對路徑 bind mount，啟動後核對掛載。依個人規則，無法滿足路徑條件先回報阻塞。

## 驗證順序

於含當次變更的隔離副本或工作樹執行。以 [scripts/isolated.sh](../scripts/isolated.sh) 指定卡號、批號及命令，範例見[隔離與重播](../docs/tracking/p0/baseline.md#隔離與重播)。先執行卡片所需測試，再於整合版驗收。下列命令依範圍選用。歷史探針見 [P0 驗收](../docs/tracking/handoff/p0.md)。避免同時執行多份 `tests/corgi`，以免[耗盡臨時埠](../docs/tracking/p4-tasks.md#結果)。

```sh
go version
go env GOMOD GOWORK GOCACHE GOMODCACHE GOTMPDIR
go test ./...
go test -race ./...
go vet ./...
go list -m -json all
```

最低版本驗證使用指定工具鏈並設定 `GOTOOLCHAIN=local`。乾淨建置以 `GOWORK=off` 排除相鄰工作區替換，逐一核對模組來源。另驗離線封裝時使用相應的建置模式與封裝清單。交付前檢查格式、契約、文件連結與來源目錄，確認沒有新測試產物。

一般 CI 僅使用模擬服務與合成資料。隔離的真實 Corgi Gateway 另行驗收，需記錄 Gateway 與 SDK 版本。付費模型及第三方 Agent 屬選驗，須有相應授權。報告分列通過、失敗、受阻及未執行，不保存金鑰或業務原文。

## 清理

保留必要的去敏驗收證據後，停用並移除本次專用容器與網路、解除掛載，清理本次可重建的臨時資料。不得全域清理或刪除其他工作的資源。依個人規則，安全可刪但尚未清理的最小目錄留下 `DELETED_SAFE.md`，仍使用或安全性待確認時留下 `KEEP.md`。交付時列出保留原因、標記位置及子代理的清理結果。
