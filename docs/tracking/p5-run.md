# P5 統一執行與結構驗證

RU-16 由本機 main `a0c454e` 開始，整合分支 `feature/ru-16`。沿用 Q1～Q48，Go 1.26 為下限，以 Go 1.26.12 與 1.27.4 驗證。JSON Schema 採用 [RU-02](p0/toolchain.md) 選定的 `github.com/santhosh-tekuri/jsonschema/v6` v6.0.3。只用合成資料。

## 派工

測試主機為本機 macOS arm64，不使用 Docker。工作樹在 `~/workspace/worktrees/rudy/`，產物在 `~/workspace/tests/rudy/RU-16/<批號>/`。

| 工作樹 | 寫入範圍 | 負責 | 案例 |
| --- | --- | --- | --- |
| ru-16-impl | `output.go`、`runner/`、`internal/validation/`、`internal/telemetry/`、`model/`、`agent/`、`corgi/`、相關 `internal/`、`examples/runner/` | Claude Opus 5.6 實作 | A02、A03、A16、A17 |
| ru-16-checks | `tests/` | Claude Sonnet 5.6 依契約撰寫黑箱驗收，不讀實作 | 同上 |

`go.mod`、`rudytest/`、文件與合流由 PM 維護。

## 結果

RU-16 於 2026-12-24 通過。Go 1.26.12 整包競態測試與 Go 1.27.4 整包測試均通過，另有 `go vet`、格式、相依差異與模組校驗。Go 1.26.0 以獨立外部模組執行[切換來源範例](../../examples/runner/report.go)的測試。

| 提交 | 內容 |
| --- | --- |
| `2c11d05`、`d8ca293` | 介面樁、相依套件與行為約定 |
| `6fb6d45`、`88851d2`、`5707993`、`f02e992` | 結構驗證、統一執行、範例與數值上限 |
| `dca2dd2` | 黑箱驗收 |

- **獨立驗收**　[tests/runner](../../tests/runner) 與各管道的結構案例由未讀實作的驗收者撰寫。首次對實作執行有一處不一致：設定無效時，`Probe` 應先回報設定錯誤。修正後全數通過。驗收者在參考實作植入 80 項缺陷，抓到 77 項，其餘 3 項與原行為等效。
- **PM 複核**　另對實作植入 41 項，抓到 35 項，5 項與原行為等效，1 項為測試缺口，已補案例。
- **請求次數**　斷線、回應遺失、回呼失敗與驗證失敗時，推論與送件都至多一次。未選用的來源沒有連線，也不取憑證。
- **資源限制**　審查時發現 `1e999999` 這類合法數值會展開成極大整數，來源可藉此耗盡 CPU，因此限制指數。
- **獨立性**　根套件、`model`、`agent` 與 `observe` 不連結 Corgi SDK。`runner` 組裝三種管道，會連結 Corgi SDK。所有正式套件都不連結 `rudytest`。
- **官方 SDK**　模擬 Gateway 新增業務契約設定後，以 `fef9d837` 重跑 12 個案例通過。

## 未驗與限制

- 未連真實模型、Agent 或 Gateway，也未驗 TLS、代理與 mTLS 和 `runner` 的組合，只在 macOS arm64 執行。
- 每次 `Run` 都建立新的用戶端，因此直連 Agent 每次重新取得名片。
- Schema 或業務契約中任何位置的數值超過指數上限都會拒絕，包含 `const`、`enum` 與 `examples`。

## 行為約定

現行約定已移至[統一執行與結構驗證設計](../architecture/design/runner.md)，本頁只保留當次驗收紀錄。
