# 批次升級工具

操作步驟見[維護手冊](../../maintenance.md#協助消費端升級)。設定與報告格式不在[相容範圍](../../release.md#相容範圍)內。

`cmd/rudy-upgrade` 是維護人員執行的命令，正式套件不引用。只用標準程式庫與 `go`、`git` 命令，不新增相依。

```sh
go run ./cmd/rudy-upgrade inventory -config projects.json -out <新目錄>
go run ./cmd/rudy-upgrade prepare -config projects.json -out <新目錄> -rudy <版本> [-corgi <版本>]
```

`inventory` 只盤點與比較。`prepare` 另外更新版本、執行回歸並產生修補檔。`-rudy` 在 `inventory` 為選填，提供時列出版本差異。版本須為精確的語意版本或虛擬版本，不接受 `latest` 與分支名稱。未指定 `-corgi` 時，Corgi SDK 採 Go 選出的版本。

## 命令列輸出

- `help`、`-h`、`--help` 把用法寫到 stdout，結束代碼為 0。
- 各案的狀態與原因寫到 stdout，進度與錯誤寫到 stderr，兩者可分開導向。參數錯誤只列原因與查看用法的方式。

## 設定

```json
{"projects": [{
  "name": "consumer-a",
  "repo": "/absolute/path",
  "ref": "main",
  "modules": ["services/server"],
  "checks": [{"name": "unit", "dir": "services/server", "command": ["go", "test", "./..."], "timeout": "10m"}],
  "env": ["DATABASE_URL"]
}]}
```

- `name` 限英數、`-`、`_`，不可重複（不分大小寫）。`repo` 為本機 Git 儲存庫的絕對路徑。`ref` 預設 `HEAD`。`modules` 預設 `["."]`。`dir` 預設第一個模組。`timeout` 預設 10 分鐘。
- 模組與 `dir` 是儲存庫內的相對路徑，不可跳出，也不可經由符號連結。
- `command` 逐項傳入，不經 shell。命令由執行者提供並信任，工具不是沙箱。
- `env` 只列要傳給檢查命令的變數名稱。未列出的變數不傳入，數值不寫入報告。
- 未知欄位、重複名稱、格式錯誤都在執行任何動作之前拒絕。

## 隔離

- 各專案從指定提交複製到 `<out>/<name>/repo`，不共用物件檔、不保留遠端。來源的提交、分支、索引、工作樹、設定與工作樹清單都不變。
- 來源有未提交修改時照常處理已提交內容，並在報告標明未包含這些修改。
- `<out>` 須不存在或是空目錄，且不在任一專案儲存庫內。
- 每案有獨立的暫存、建置快取與模組快取。沿用執行者的 Go 代理與校驗設定，不繼承 `GOFLAGS`、`GOWORK`。Go 工具鏈沿用 `GOTOOLCHAIN`。
- 工具不提交、合併、推送或部署。變更留在隔離副本，另存為 `<out>/<name>/upgrade.patch`，可用 `git apply` 套回指定提交，含新增、刪除與二進位檔。

## 處理順序

1. **盤點**　每個模組列出 Go 下限、工具鏈、`go.mod` 宣告版本、Go 實際採用的 Rudy 與 Corgi SDK 版本、是否間接、替換來源、取得方式（`module` 或 `vendor`）及是否受 `go.work` 影響。
2. **辨識替換**　檢查 `go.mod` 與 `go.work` 中對實際採用版本生效的替換，含同一儲存庫內的路徑、其他模組與限定版本的替換。沒有生效的宣告另列為提醒，不當成阻礙。Rudy 或 Corgi SDK 有生效的替換時該案為 `blocked`，不自動移除。
3. **舊路徑**　若直接依賴其他 GitHub 擁有者的 `corgi/sdks/go` 模組，工具標記為 `blocked`，請核對是否應改用正式路徑。
4. **沒有使用 Rudy**　模組既沒有 Rudy 也沒有 Corgi SDK 時不修改。專案所有模組都沒有 Rudy 時為 `skipped`。
5. **升級前回歸**　先在未修改的副本執行檢查，用來區分原有失敗與升級造成的失敗。
6. **更新**　使用 `go get` 與 `go mod tidy`。原本有已提交的 `vendor/` 時重新產生（工作區使用 `go work vendor`）。不改 Go 原始碼。
7. **核對**　重新讀取實際採用版本。不等於指定版本時為 `failed`。目標低於現用版本時為 `blocked`，不自動降版。
8. **升級後回歸**　重跑相同檢查。檢查改動的檔案不得混入修補檔，修補檔只含第 6 步的變更。

## 補充約定

- **檢查環境**　基底只含 `PATH`、`HOME`、`USER`、`LANG`、`LC_ALL`、`TZ`、各案獨立的暫存與快取變數，`GOENV=off`、`GOFLAGS=-modcacherw`，以及執行者有效的 `GOPROXY`、`GOSUMDB`、`GONOSUMDB`、`GONOPROXY`、`GOPRIVATE`、`GOVCS`、`GOTOOLCHAIN`。其他變數須列在 `env`。
- **目標版本的替換**　對現用版本未生效、但對目標版本生效的替換，同樣為 `blocked`（`replace_active`）。能從列入 `modules` 的模組判定時不執行更新，其餘在更新後核對時判定，並留下修補檔供查。
- **只有 Corgi SDK 的模組**　專案另有模組使用 Rudy 時，只有指定 `-corgi` 才更新這類模組，否則不變。
- **順序與中斷**　專案依設定順序逐一處理。SIGINT、SIGTERM 與 SIGHUP 都算中斷，結束代碼為 1。
- **設定錯誤與單案失敗**　設定內容、`repo` 不存在或不是 Git 儲存庫、空的 `command`、JSON 尾端多餘內容為設定錯誤，回 2。`ref` 不存在，或指定提交中的模組、`dir` 不存在或經由符號連結，為該案 `failed`（`prepare_failed`），不影響其他案。路徑字面上跳出儲存庫（絕對路徑或 `..`）屬設定錯誤。
- **報告**　`report.md` 以中文呈現狀態，並附狀態代碼。`log` 與 `patch` 都是相對於 `<out>` 的路徑。`inventory` 指定目標版本時，各模組以 `differences` 列出差異，每項為 `{"module","actual","target"}`，沒有差異時為空陣列。

- **使用的判定**　以模組的 `go.mod` 有宣告為準，含間接相依。只出現在工作區其他模組或模組圖中的 Rudy、Corgi SDK 仍列入報告，但不更新，版本不符只列提醒。
- **未使用 Rudy**　`prepare` 為 `skipped`，有替換時原因照列。`inventory` 一律為 `inventoried`。
- **設定格式**　檢查名稱與專案名稱的格式限制相同。`projects` 為空或模組重複為設定錯誤。`go.mod`、`go.sum`、`go.work`、`vendor` 為符號連結時該案 `failed`。
- **未執行的檢查**　記為 `not_run`，結束代碼為 -1。逾時與無法啟動也是 -1。
- **版本不符**　仍留下修補檔供查，狀態為 `failed`。`prepare` 也列出 `differences`。
- **環境例外**　`env` 列出 `GOFLAGS` 時改用執行者的值，`GOWORK` 不會。
- **過早中斷**　尚未建立 `<out>` 時只回 1，沒有報告。
- **平台**　支援 macOS 與 Linux。其他平台可編譯，執行時回報不支援。

## 結果

| 狀態 | 意義 |
| --- | --- |
| `passed` | 已是指定版本或已更新，且升級後的檢查全部通過 |
| `failed` | 準備、更新、核對失敗，或升級後的檢查失敗、逾時 |
| `blocked` | 有生效的替換、舊路徑或需要降版，須由專案先處理 |
| `unverified` | 更新成功，但沒有設定檢查 |
| `skipped` | 專案沒有使用 Rudy |
| `inventoried` | 只盤點，盤點完成 |

單一專案的任何失敗都不影響其他專案，全部依設定順序列出。`inventory` 遇到替換時仍為 `inventoried`，並列出阻礙原因。每項檢查分別記錄升級前後的結果、結束代碼與時間：`passed`、`failed`、`timeout`、`not_run`。升級前就失敗的檢查須明確標示。逾時須結束該命令啟動的整個程序群組。

`<out>/report.json` 供程式讀取，`<out>/report.md` 供人閱讀，內容一致，採繁體中文。輸出記錄只放在 `<out>/<name>/logs/`，報告只列路徑，不收錄命令輸出、環境變數數值或網址中的憑證。`report.json` 頂層為：

```json
{"command": "prepare", "startedAt": "…", "target": {"rudy": "v0.1.0", "corgi": ""},
 "projects": [{
  "name": "consumer-a", "status": "passed", "reasons": [{"code": "…", "message": "…"}],
  "commit": "<40 位>", "sourceDirty": false,
  "modules": [{
    "dir": "services/server", "path": "example.com/server", "workspace": false, "source": "module",
    "before": {"go": "1.26.0", "toolchain": "", "rudy": {"declared": "v0.0.1", "actual": "v0.0.1", "indirect": false, "replace": ""}, "corgi": null},
    "after": null
  }],
  "checks": [{"name": "unit", "before": {"status": "passed", "exitCode": 0, "seconds": 1.2, "log": "…"}, "after": null}],
  "patch": "consumer-a/upgrade.patch", "changedFiles": ["services/server/go.mod"], "warnings": []
 }]}
```

`after` 與 `corgi`、`rudy` 沒有資料時為 `null`。沒有變更時 `patch` 為空字串。原因代碼至少有 `replace_active`、`legacy_corgi_path`、`downgrade`、`version_mismatch`、`checks_failed`、`checks_missing`、`prepare_failed`、`update_failed`。

結束代碼：全部為 `passed`、`skipped` 或 `inventoried` 時為 0，任一案為其他狀態時為 1，參數或設定錯誤時為 2。中斷時結束子程序，並為已完成的專案寫出報告，其餘記為 `failed`，原因 `interrupted`。
