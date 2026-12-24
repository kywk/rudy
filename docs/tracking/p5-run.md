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

沒有另外說明的規則，沿用 [P2](p2.md#行為約定)、[P3](p3.md#行為約定)、[P4](p4.md#行為約定)、[RU-15](p4-tasks.md#行為約定) 與 [P5](p5.md#觀測約定)。`runner` 為組裝入口，管道套件不引用它。

### 結構驗證

- `OutputSchema` 須為 JSON 物件，且可編譯。沒有 `$schema` 時採 Draft 2020-12，另支援套件內建的各版方言。`$ref` 可引用同一份文件，或套件內建的 json-schema.org 標準 Schema。引用其他文件、不認得的 `$schema`、以單一詞彙（`/meta/…`）作為 `$schema`，或無法編譯時為 `InvalidRequest`、`not_sent`、零連線，不取憑證。任何情況都不連線或讀檔取得 Schema。`format` 依方言的預設規則，Draft 7 以前會核對，2019-09 起只作註記。`pattern` 採 Go 正規表示式，不支援 lookahead。
- 模型的 `Generate`、`Stream`，以及 Agent 與 Corgi 的 `Send`、`Stream`，在請求帶有 `OutputSchema` 且當次結果為 `completed` 時驗證。依紀錄的操作沒有 Schema，由消費端以 `rudy.VerifyOutput` 驗證。
- 驗證對象為 `Data`。`Data` 為空且 `Text` 為有效 JSON 時採用 `Text`，並填入 `Data`。數值不經浮點數轉換。指數絕對值超過 4096 的數值，在成果中視為不符，在 Schema 中視為無法編譯，避免展開極大數值而耗盡資源。
- 不改變 `Status`、`RawOutput` 與 `Receipt`，不修改傳入的結果或其任務紀錄，不發出任何請求。

| 情況 | `Verification.Schema` | 錯誤 |
| --- | --- | --- |
| 符合 | `verified` | 無 |
| 不符 | `failed`、`output_schema_mismatch` | `VerificationFailed`，`SourceCode` 相同 |
| 沒有可用的 JSON | `failed`、`invalid_output` | `InvalidResponse`，`SourceCode` 相同 |
| 沒有要求 Schema，或尚未完成 | `unverified`，原因為空 | 無 |

- 結構失敗時整體改為 `failed`，整體原因採結構的代碼，整體原已 `failed` 時保留原因。結構通過不改變整體狀態，因此沒有回條的模型與 Agent 最多為 `unverified`。
- 模型拒答或要求工具時沒有結構化成果，專用介面不驗證，也不附錯誤。
- 已有其他錯誤時保留原錯誤，不驗證。`VerifyOutput` 的 Schema 為空時原樣回傳。無法編譯時不論結果是否完成均為 `InvalidRequest`，結果不變。

### 直連 Agent 的回條政策

- A2A 1.0 沒有標準回條，Rudy 無法驗證外部 Agent 的回條。政策為 `required` 時，`Send` 與 `Stream` 為 `UnsupportedCapability`、`not_sent`、零連線。
- `completed` 的結果依政策標示。`if_present` 與預設為 `unverified`、`receipt_missing`。`disabled` 為 `unverified`、`receipt_disabled`。查回先前送出的任務而目前政策為 `required` 時為 `failed`、`receipt_missing`。`Verification.Receipt` 與整體相同，專用介面不附錯誤。
- 未完成的結果各項維持 `unverified`、原因為空。

### Corgi 的業務契約

- 目標設有業務契約時，`Send` 與 `Stream` 在核對名片後、送件前驗證輸入。Gateway 只公布契約，不驗證輸入。
- 驗證對象與 Gateway 交給 Agent 的任務輸入相同。只有一個 JSON 片段時為該 JSON，只有一個文字片段時為 `{"text": …}`，其餘為 `{"parts": […]}`，內容為送出的片段。
- 不符為 `InvalidRequest`、`not_sent`，`SourceCode` 為 `input_contract_mismatch`。契約無法編譯或引用外部文件為 `UnsupportedCapability`、`not_sent`。契約可為布林值。方言與數值上限的規則同上。
- `Resolve` 與 `Discover` 不驗證契約。

### 統一執行

- `Run` 依 `source.Kind` 只使用一個管道，其他管道不建立用戶端、不連線。來源設定無效時同該管道的 `New`，狀態為 `not_sent`。`RemoteDeadline` 非零一律為 `UnsupportedCapability`、`not_sent`、零連線。
- 工作至多送出一次。任何錯誤、中斷或驗證失敗都不重新推論或派工，也不改用其他來源。
- `OnEvent` 為 nil 時，模型用 `Generate`，Agent 與 Corgi 用 `Send`，受理後等待。`OnEvent` 非 nil 時用 `Stream`，來源不支援串流為 `UnsupportedCapability`、`not_sent`，不自行降級。
- 取得任務識別碼後、開始等待前呼叫 `OnTask` 恰好一次。模型、立即訊息與沒有任務識別碼時不呼叫。`Send` 回覆已結束的任務時仍呼叫，Corgi 會先查件取得成果。回呼失敗時停止，原樣回傳該錯誤與目前結果，不等待、不取消。
- 送件結果不明或被拒時直接回傳，不自動查回，由消費端依[使用方式](../corgi-integration.md#受管任務)處理。
- 串流在取得任務識別碼後因 `Unavailable` 或 `Timeout` 中斷，且呼叫端未取消、任務尚未結束時，改以查件等待最終結果，之後不再交付事件。回呼失敗不適用。`Timeouts.Wait` 為串流與後續等待合計的上限。
- 需要輸入或授權、等待期限已到、呼叫端取消與查件失敗，結果同各管道的 `Wait`。
- 回呼收到的 context 帶有呼叫端的值，期限與取消也只來自呼叫端。

完成的結果依序核對，傳回第一項錯誤，各項驗證結果都保留在 `Verification`：

1. 模型拒答為 `InvalidResponse`，`SourceCode` 為 `refusal`，說明以 JSON 字串放入 `Metadata["model.refusal"]`。模型要求工具為 `InvalidResponse`，`SourceCode` 為 `tool_calls`，不執行。兩者狀態仍為 `completed`，不驗證結構。
2. 回條不符政策為 `VerificationFailed`，`SourceCode` 為回條的原因。`required` 只接受 `verified`。`if_present` 接受 `verified`、`receipt_missing` 與 `receipt_partial`，不接受 `failed` 或 `receipt_keys_unavailable`。`disabled` 與模型不核對。
3. 結構驗證的錯誤，規則同上表。

因此錯誤為 nil 且 `Status` 為 `completed` 時，成果符合設定的政策。`failed`、`cancelled`、`rejected` 由來源確認時不附錯誤，呼叫端仍須檢查 `Status`。

### 來源管理

| 操作 | 模型 | 直連 Agent | Corgi |
| --- | --- | --- | --- |
| `CheckConnection` | 同 `model` | 同 `agent` | 同 `corgi` |
| `Discover` | 每個模型一筆，`Available` 為 true | 一筆，`ID` 為名片名稱，`Available` 為 true | 每個別名一筆，`Status` 為原文，只有 `available` 時 `Available` 為 true |
| `Capabilities` | 宣告的能力，不連線 | 核對名片，支援時回傳 `streaming` | 以 `Resolve` 核對目標，支援時回傳 `streaming` |
| `Probe` | 同 `model` | `UnsupportedCapability`，零連線 | 同左 |

- 失敗時回傳 nil 或空白結果，錯誤同各管道。`Probe` 失敗時仍回傳狀態。設定無效時一律先回報設定錯誤。不建立子專案。

### 觀測

- `Run` 只觀測一次，操作名稱為 `run`，結果含最終狀態、驗證、用量與錯誤。內含的送件、等待、查件與取公鑰不另計，其重試計入 `Retries`。設定無效時同樣觀測。
- 回呼內另外呼叫 Rudy 時，該操作照常各自觀測，重試不計入 `run`。
- 來源管理操作沿用各管道的觀測，每次一筆。`Capabilities` 對 Agent 為 `discover`，對 Corgi 為 `resolve`。模型的 `Capabilities` 與不支援的 `Probe` 不觀測。
- 專用介面的結構驗證在觀測前完成，`Observation.Verification` 為驗證後的整體狀態。錯誤與觀測不含 Schema、資料或欄位路徑。
