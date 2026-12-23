# RU-01 開工基準

2026-12-23，PM／整合。沿用 Q1～Q48 與 A00 設計交接。以下是開工時點的本機觀察，未更新遠端參照。三庫實體根目錄均為 `~/kywk/project/<庫名>`，沒有 CodeGraph 索引。已先讀各庫 AGENTS.md。

| 庫 | 分支與提交 | 工作樹及取得方式 |
| --- | --- | --- |
| Rudy | main，接手時已初始化、尚無提交。既有 28 份文件原樣存為 `4da43522d22c17e19030037d74ec5d3d6793748d` | 原先僅一棵工作樹，沒有遠端或已發布版本。建立 `github.com/kywk/rudy` 單一模組，根套件暫無公開 API |
| Corgi | main，`7d288704fdddcce726ccd9de247c3da67da5f199`，有 origin | 168 修改、86 刪除、81 未追蹤、無暫存。另有分離工作樹 `5fd9834fd63ffe2bcfe45e7a7b9da382954687a1`，未使用。只從指定提交取樣 |
| Bloodhound | main，`bf2bea4aa57f9c26f87d811285bca297b2f673c0`，有 origin | 單一工作樹，乾淨。`bloodhound` 要求 Go 1.25.0，使用隔離副本重播 |

Corgi Gateway 模組 `github.com/whippet/corgi` 宣告 Go 1.26.0、toolchain go1.27.5。獨立 SDK `github.com/whippet/corgi/sdks/go` 宣告 Go 1.23，提交子樹 `51c592dae3144abf7e0edc851831dfa240321d9e`。工作樹另改動 OpenAPI、資料面及三語 SDK，含 `nodeId` 改為 `agentId`。不可將這些變動或 Git 樹識別碼當作已發布版本或 Go 模組校驗碼。

收尾抽查時，Bloodhound 維持乾淨，Corgi 的 HEAD 未變，但工作樹已有 184 修改、87 刪除、92 未追蹤。這是並行開發中的觀察值。RU-13 開始前重新盤點，P0 僅以表列提交驗證。

## 隔離與重播

在 macOS arm64 使用 `pwd -P`、`git status -sb -uall`、`git worktree list --porcelain`、`git rev-parse HEAD`、`git remote`、`git diff --stat` 及 `git diff --cached --stat` 盤點。工作樹均在 `~/workspace/worktrees/rudy/` 下。第一波由 `ru-01` 合回 `p0`（feature/p0），第二波由 `ru-02`、`ru-03`、`ru-04` 共用該提交，各自寫入專屬檔案，由整合者在 `checks` 分批提交。Go 1.26 升級另用 `go126` 工作樹，RU-02 只寫工具鏈樣本與選型紀錄，PM 負責根目錄、共用文件、跨庫重播與整合。

| 卡片與負責人 | 工作樹 | 寫入範圍 | 案例 |
| --- | --- | --- | --- |
| RU-01 PM | ru-01 | go.mod、doc.go、scripts/isolated.sh、本頁及任務表 | A00、A01 |
| RU-02 Go 平台 | ru-02 | docs/tracking/p0/toolchain.md、tests/p0/toolchain/ | A01、A05、A07、A09 |
| RU-03 Corgi 整合 | ru-03 | docs/tracking/p0/corgi.md、tests/p0/corgi/ | A13、A16、A21 |
| RU-04 消費端驗證 | ru-04 | docs/tracking/p0/bloodhound.md、tests/p0/bloodhound/ | A02、A10、A23 |

在隔離工作樹內，將下例的 Go 路徑換成指定版本的絕對路徑。腳本將產物分到 `~/workspace/tests/rudy/<卡號>/<批號>/`，透過 `RUDY_TEST_ROOT` 供命令使用。不同卡片或並行執行使用不同目錄。重播時換新批號，結束時只清理本次資料。未使用 Docker。

```sh
go_bin="$HOME/go/pkg/mod/golang.org/toolchain@v0.0.1-go1.26.12.darwin-arm64/bin/go"
bash scripts/isolated.sh RU-01 go126-1223 "$go_bin" version
bash scripts/isolated.sh RU-01 go126-1223 "$go_bin" env GOMOD GOWORK GOCACHE GOMODCACHE GOTMPDIR
bash scripts/isolated.sh RU-01 go126-1223 "$go_bin" list -m
```

第一波的原始下限已由 [Q36](../../requirements/decisions.md) 更新取代。升級後實測 Go 1.26.12（最低系列）與 1.27.4（主要開發版），均讀到本樹的 go.mod 及正確模組路徑。GOWORK 為 off，GOTOOLCHAIN 為 local，快取與暫存路徑均在卡片目錄。A01 在本卡僅確認環境，第三方相依實測交由 RU-02。P0 不變更其他儲存庫、不對外發布或呼叫付費服務。
