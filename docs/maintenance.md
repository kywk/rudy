# 維護手冊

供 Rudy 維護者發布版本、協助消費端升級與排除故障。版本承諾與批次升級的用法見[模組設計、發布與升級](release.md)，執行規則見[連線與執行規則](operations.md)。

## 已發布版本

標籤不可移動。校驗值可用[發布後檢查](#發布後)重驗。

| 版本 | 提交 | 模組校驗值 | 紀錄 |
| --- | --- | --- | --- |
| `v1.0.0-rc.1`，候選版 | `746cba8b0cd598c185b55aaca5a70071a7ea7ba4` | `h1:aC1dHVUw8sxGMQ/Nfm3FFcd7T1wOY4hqGU62plT2dyY=` | [驗收與發布](tracking/v1/rc1.md) |
| `v0.2.0`，含介面調整 | `0844f25b26c7e4f1ac2b9c07b9cd0d97b14a5fa5` | `h1:unPPEhw4sI5KSGrJaW4gW3CQ7rRcGreU7DDFmMISYRU=` | [介面約定與驗收](tracking/v1/v0.2.0.md#驗收結果) |
| `v0.1.2` | `7db7774bd08988233cc2322966cedcf6cafe6b1f` | `h1:6LhpXfXWpUbsGElnSpy1yXHcqKiTjBIkHgnyudS18vc=` | [補強與驗收](tracking/p7.md#v012-補強) |
| `v0.1.1`，首次附批次升級工具 | `23e47e45b4174f59b076fabe92a8236c8cb12358` | `h1:vnP4S5rLsJsOl/EX613rMa+zZzunstMlMSl2ZWMucgE=` | [工具](tracking/p7.md#ru-23-結果)、[補強與驗收](tracking/p7.md#v011-補強) |
| `v0.1.0` | `aa26e2a64cb53e62b58d654e332355266256802a` | `h1:qK7jPfFsmXnkcWQrcFQKkQcUFar6fvQXavkgIyj+wl8=` | [交付審查](tracking/p6.md#ru-22-結果) |

以上版本均使用 Corgi Go SDK v0.1.0、A2A 1.0，最低 Go 1.26.0。版本間的差異與升級步驟見[變更紀錄](../CHANGELOG.md)。

## 準備環境

- 所有命令都在工作樹根目錄，透過 [`scripts/isolated.sh`](../scripts/isolated.sh) 執行，快取與產物會放在 `~/workspace/tests/rudy/<卡號>/<批號>/`。
- 隔離環境不會自動切換 Go 版本，執行前須將要驗證的 Go 放在 `PATH` 最前方。

從儲存庫建立工作樹。沒有儲存庫時，先執行 `git clone https://github.com/kywk/rudy`。查核或協助升級時使用最新的 `main`，檢查腳本與手冊才會是同一版：

```sh
mkdir -p ~/workspace/worktrees/rudy
git fetch origin
git worktree add --detach ~/workspace/worktrees/rudy/check origin/main
cd ~/workspace/worktrees/rudy/check
```

用完後回到主要工作樹，以 `git worktree remove ~/workspace/worktrees/rudy/check` 移除。

切換 Go 版本。工具鏈同樣下載到 `~/workspace/`：

```sh
use_go() {
    unset GOROOT
    local root
    root=$(GOMODCACHE="$HOME/workspace/tests/rudy/toolchains/mod" GOTOOLCHAIN="go$1" go env GOROOT) || return
    export PATH="$root/bin:$PATH" GOTOOLCHAIN=local
    go version
}
use_go 1.26.0
```

| 用途 | 版本 | 必要檢查 |
| --- | --- | --- |
| 最低版本 | 1.26.0，即 `go.mod` 的 `go` | 全部測試、封裝預演 |
| 最低系列修補版 | 1.26.12，隨 Go 1.26 更新 | 全部測試、競態、vet、弱點 |
| 建議與開發版本 | 1.27.5，即 `go.mod` 的 `toolchain` | 全部測試、競態、vet、相依整理、弱點、封裝預演 |

## 發布版本

以下以已發布的 `v1.0.0-rc.1` 為例，下次發布須換成新版號。驗收紀錄可在預演後另行提交，標籤只能指向通過驗收的候選提交。推送與標記會公開內容且無法收回，須先取得授權。

### 發布前

1. **建立分支**　從最新的遠端 `main` 建立工作樹，分支名稱用 `release/v1.0.0-rc.1`。分支與標籤同名時，Git 會優先採用標籤，合併時可能取錯對象。

    ```sh
    git fetch origin
    git worktree add --no-track -b release/v1.0.0-rc.1 ~/workspace/worktrees/rudy/rc1 origin/main
    cd ~/workspace/worktrees/rudy/rc1
    ```

2. **更新內容**　提交前改好[變更紀錄](../CHANGELOG.md)、`README.md` 的安裝指令、[release.md](release.md) 的目前版本與升級指令。標籤包含的文件之後無法修改。變更紀錄須列出相容性影響、升級步驟，以及 Go、協定與 Corgi SDK 的版本變動。公開介面有變動時，先依[相容範圍](release.md#相容範圍)判斷要提高哪一級版號，再依 `tests/api` 檔案開頭的說明更新清單。測試會比對公開介面與 JSON 格式，未更新的變動會失敗。
3. **驗證程式**　依[版本表](#準備環境)以三個 Go 版本執行，各用不同批號。逐版執行全部測試，因為同時跑多份 `tests/corgi` 會耗盡本機臨時埠。

    ```sh
    use_go 1.26.12
    bash scripts/isolated.sh release go12612 go test ./...
    bash scripts/isolated.sh release go12612 go test -race ./...
    bash scripts/isolated.sh release go12612 go vet ./...
    bash scripts/isolated.sh release go12612 go mod tidy -diff
    bash scripts/isolated.sh release go12612 go run golang.org/x/vuln/cmd/govulncheck@latest ./...
    ```

    弱點檢查須沒有發現問題。最低版 1.26.0 的標準函式庫有已知弱點，檢查一定失敗，因此不在該版執行。消費端應使用沒有已知弱點的修補版建置，例如 1.26.12 或 1.27.5。

4. **驗證真實 Gateway**　傳輸、A2A 或 Corgi 的程式有變動時，依[真實 Gateway 驗收](../tests/gateway/README.md)執行。
5. **預演封裝**　提交後，以最低版與建議版本各執行一次。每次使用新批號，例如 `pack1260-1`、`pack1275-1`，兩次的校驗值須相同，並記下輸出的 `h1:` 值。

    ```sh
    use_go 1.26.0
    bash scripts/isolated.sh release pack1260-1 bash tests/candidate/check.sh "$(git rev-parse HEAD)" https://proxy.golang.org v1.0.0-rc.1
    ```

    預演會模擬外部消費端：下載正式版號、執行範例、核對相依，再以 `vendor` 在空快取下離線建置。它不需要推送，也不會在儲存庫建立標籤。

6. **獨立驗收**　由未參與實作的人，從規格驗證這次的變更。

### 推送與標記

取得明確授權後，從驗收紀錄取出候選提交，在指向該提交的乾淨工作樹執行。若改選其他提交（含文件提交），須重新預演並重驗受影響項目。下列命令會將候選提交推為遠端 main，後續驗收文件另行處理。`main` 與標籤會一起推送，任一方被拒絕時兩者都不更新：

```sh
rev=<預演通過的完整提交>
test "$(git rev-parse HEAD)" = "$rev" &&
git fetch origin &&
git merge-base --is-ancestor origin/main "$rev" &&
git tag -a v1.0.0-rc.1 -m "Rudy v1.0.0-rc.1" "$rev" &&
git push --atomic origin "${rev}:refs/heads/main" refs/tags/v1.0.0-rc.1
```

任一步失敗就停止，不要單獨執行後面的命令。`${rev}` 的大括號不可省略，否則 zsh 會改變內容。

- **遠端 `main` 已前進**　`merge-base` 會失敗。將遠端 `main` 併入發布分支，重跑驗證與預演，再重新執行。
- **推送被拒絕**　以 `git ls-remote --tags origin v1.0.0-rc.1` 查詢。沒有輸出時，以 `git tag -d v1.0.0-rc.1` 刪除本機標籤後重試。遠端已有該標籤時，同樣刪除本機標籤，再改用下一個版號重新準備發布。

### 發布後

以公開來源與全新快取核對提交、校驗值及建置結果：

```sh
bash scripts/isolated.sh release public bash tests/candidate/published.sh v1.0.0-rc.1 "$rev" "h1:<預演的校驗值>"
```

通過後，在本文件的版本表與該版紀錄補上結果，並通知消費端。最後回到主要工作樹更新 `main`，只清理這次建立的項目：

```sh
cd <主要工作樹>
git switch main && git pull --ff-only origin main
git worktree remove ~/workspace/worktrees/rudy/rc1
git branch -d release/v1.0.0-rc.1
# 僅清理本次建立且已確認無人使用的批號，保留其他批次。
```

### 發布後才發現問題

公開的 Go 代理與校驗服務會永久保存內容，刪除或移動標籤只會造成校驗失敗。請依序處理：

1. 通知消費端停留在前一版，並說明影響範圍。
2. 修正後發布下一個修訂版。
3. 問題版本不應再被選用時，在新版的 `go.mod` 加入 `retract v1.0.0-rc.1 // 原因`。消費端查詢更新時會看到提醒，已使用該版的專案仍可建置。

## 離線與內部來源

| 環境 | 做法 |
| --- | --- |
| 使用內部 Go 代理 | 設定 `GOPROXY`。無法連到公開校驗服務時，由內部代理轉送，或停用 `GOSUMDB` 並以上方版本表核對 `go.sum` |
| 使用 Git 鏡像 | 以 Git 的 `insteadOf` 將 `https://github.com/kywk/rudy` 導向鏡像，並將模組列入 `GOPRIVATE`。這會略過公開校驗服務，須以上方版本表核對 `go.sum`。相依模組也須有來源 |
| 完全離線 | 在可連線的環境執行 `go mod vendor` 並提交 `vendor/`，建置時設定 `GOFLAGS=-mod=vendor GOPROXY=off` |

正式建置不使用 `replace`，也不依賴相鄰的原始碼目錄。

## 更新相依

- 以 `go list -m -u all` 查看更新，每次只更新一個用途的套件，完成後執行 `go mod tidy`。`go mod download all` 會在 `go.sum` 留下多餘校驗值，之後也要執行 `go mod tidy`。
- **OpenAI 與 A2A SDK**　重跑模型與 Agent 的全部測試。特別確認重試仍已停用、每次推論只送一個請求，以及 `data` 的原始數值沒有改變。
- **Corgi SDK**　RC 沿用 `github.com/kywk/corgi/sdks/go` v0.1.0。以 `go list -m -json github.com/kywk/corgi/sdks/go` 檢查實際版本及替換。升級前核對 Corgi ADR-0021 的凍結範圍及 Go 介面比對結果（補充承諾 `641af03c` 已合回 Corgi main），再確認 Corgi 已發布正式標籤，再重跑 `tests/corgi` 與真實 Gateway 驗收。通用缺口在 [Corgi 修正](adr/0003-corgi-sdk.md)。
- **最低 Go 版本**　調高會影響所有消費端，列為相容性變更。

## 協助消費端升級

1. 依[批次升級](release.md#跨專案批次升級)準備設定檔，先執行 `inventory`，再執行 `prepare`。兩次使用不同的輸出目錄。`PATH` 中的 Go 須符合所有專案的最低版本。隔離環境不讀取 `go env -w` 的設定，私有代理等設定須以環境變數提供：

    ```sh
    bash scripts/isolated.sh upgrade 01 go run ./cmd/rudy-upgrade inventory -config <設定檔> -out <盤點目錄> -rudy v1.0.0-rc.1
    bash scripts/isolated.sh upgrade 01 go run ./cmd/rudy-upgrade prepare -config <設定檔> -out <升級目錄> -rudy v1.0.0-rc.1
    ```

    設定檔列出各專案的提交、模組目錄與檢查命令：

    ```json
    {
      "projects": [
        {
          "name": "example",
          "repo": "/絕對路徑/example",
          "ref": "main",
          "modules": ["."],
          "checks": [{ "name": "test", "command": ["go", "test", "./..."], "timeout": "10m" }]
        }
      ]
    }
    ```

    檢查命令沿用執行者的 `PATH`，須先備妥各專案需要的工具，例如 JDK、Python、Node.js 或 Docker 映像。`JAVA_HOME` 等其他環境變數須列入該專案的 `env` 才會傳入。

2. 逐案閱讀 `report.md`，依下表處理。一案失敗不影響其他案，但命令的結束代碼會是 1。
3. 工具只讀取已提交的內容。專案修正後須先提交，再以新的輸出目錄重跑。
4. 各專案自行審查、合併與部署。維護者不代為合併。
5. 處理完後刪除輸出目錄。其中含模組與建置快取，可能達數 GB。

| 結果 | 處理 |
| --- | --- |
| `passed` | 從報告列出的提交建立新分支，套用 `upgrade.patch`，再執行該專案的完整驗收 |
| `skipped` | 沒有使用 Rudy。若列出 `legacy_corgi_path`，仍須改用正式的 Corgi SDK 路徑 |
| `unverified`，`checks_missing` | 沒有設定檢查。補上 `checks` 後重跑，驗證前不要套用修補檔 |
| `blocked`，`replace_active` | 移除對 Rudy 或 Corgi SDK 的本機替換，改用正式版本 |
| `blocked`，`legacy_corgi_path` | 檢查其他 GitHub 擁有者的 `corgi/sdks/go` 相依，確認可遷移後改用 `github.com/kywk/corgi/sdks/go` |
| `blocked`，`downgrade` | 目標版本低於現用版本，確認指定的版號 |
| `failed`，`checks_failed` | 比較升級前後的結果。升級前就失敗時，先確認本機是否缺少檢查需要的工具，排除後才視為專案原有問題。其餘對照變更紀錄 |
| `failed`，`version_mismatch` | 更新後實際採用的版本與指定不同。比對報告的版本表，找出拉高版本的相依。模組沒有程式引用 Rudy 時也會發生，確認是否仍需要這個相依 |
| `failed`，`prepare_failed` | 無法準備副本，例如提交、模組或目錄不存在，或 `go.mod` 無法讀取。依原因訊息處理 |
| `failed`，`update_failed` | `go get`、`go mod tidy` 或重建 `vendor` 失敗。查看 `<out>/<專案>/logs/` |
| `failed`，`interrupted` | 執行中斷，該案尚未完成。重跑 |

工具只準備相依變更，不修改 Go 原始碼。處理順序與報告格式見[工具設計](architecture/design/upgrade.md)。

## 排除故障

先記下 Rudy 版本、操作名稱、錯誤類別、`SourceCode`、HTTP 狀態碼與追蹤識別碼。不要蒐集金鑰、提示詞或回應原文。

### 呼叫失敗

| 現象 | 查核與處理 |
| --- | --- |
| `InvalidConfig` | 設定錯誤或 TLS 憑證驗證失敗。以 `errors.As` 讀取 `Reason`，設定錯誤會指出欄位 |
| `EndpointDenied` | 目的地未核准，或名片網址與端點不同。確認後更新允許清單，不要全面放寬。來源要求重新導向時一律拒絕，須將端點改為最終網址。送件時遇到重新導向屬結果不明 |
| `AuthenticationFailed`、`PermissionDenied` | 確認金鑰與授權範圍。Corgi 目錄對無效金鑰也回 `PermissionDenied` |
| `UnsupportedCapability` | 來源沒有該能力，例如外部 Agent 不能依訊息識別碼查回。改用支援的操作或來源 |
| `InvalidRequest`，Corgi 且沒有代碼 | 別名不存在或已下架 |
| `Unavailable`，A2A 或 Corgi 的事件串流 | 串流中斷，或超過 `MaxResponseBytes`。有任務識別碼時以 `Get` 或 `Wait` 接續，不要重送 |
| `Unavailable`，`agent_paused` | Agent 已暫停，不能送新件。既有任務仍可查件或取消，不要先呼叫 `Resolve` |
| `RateLimited`、`QuotaExceeded` | 依 `RetryAfter` 等待，或調整 LLM Gateway 的額度。預算由 Gateway 管理 |
| `Timeout` | 先看狀態是否為 `unknown`。本機等待到期不會取消遠端任務 |
| `InvalidResponse` | 來源格式錯誤、協定欄位重複、立即回覆不是 `ROLE_AGENT`，JSON 巢狀過深，或超過 `MaxResponseBytes`。請來源修正，不要略過檢查 |
| `VerificationFailed` | 任務可能已完成。保留 `completed` 並查核回條或 Schema，不要重新派工 |

### 結果不明

`errors.Is(err, rudy.UnknownOutcome)` 成立時，來源可能已經執行。**不要直接重送。**

1. Agent 與 Corgi 保留 `Result.Task`，內含來源、目的地與訊息識別碼。模型呼叫沒有任務紀錄，保留自己的 `RequestID` 與 `MessageID`，有追蹤識別碼時一併保留。
2. 有任務識別碼時，用原來源的 `Get` 或 `Wait` 接續。
3. 沒有任務識別碼時，Corgi 使用 `Recover`，外部 Agent 與模型沒有共用的查回方式，由來源的管理者依保留的識別碼查核。
4. 查無紀錄仍不代表來源未執行。是否重新派工由消費端依業務規則決定，並使用新的訊息識別碼。

取消的回應遺失時，先查原任務狀態，不要直接再送取消。詳見[任務恢復](adr/0005-task-recovery.md)與[停止查證](adr/0006-cancellation-and-stop.md)。

### 建置與發布失敗

| 現象 | 原因與處理 |
| --- | --- |
| `快取中的 … 不是來自 …，請換批號` | 同一批號留有前一次預演的版本。換新批號 |
| `go.mod requires go >= 1.26.0` | `PATH` 中的 Go 過舊。依[準備環境](#準備環境)指定工具鏈 |
| `missing go.sum entry` | 消費端加入匯入後尚未執行 `go mod tidy` |
| `checksum mismatch` | 內容與公開紀錄不同。停止使用，核對代理、鏡像與替換，不要刪除 `go.sum` 略過 |
| 推送標籤後公開來源找不到版本 | 代理可能暫存了「找不到」的結果。稍後重跑發布後檢查，不要移動標籤 |
| `tests/corgi` 出現大量連線失敗 | 同時執行多份測試耗盡本機臨時埠。改為逐一執行 |
| 隔離目錄無法刪除 | Go 模組快取是唯讀。先對該批號目錄執行 `chmod -R u+w` |

## 維護交接

接手時依序確認：

1. 閱讀 [AGENTS.md](../AGENTS.md) 與[目前交接](tracking/handoff/start.md)，核對分支、未提交修改與未推送提交。
2. 重跑目前版本的[發布後檢查](#發布後)，確認環境可重現公開版本。
3. 從[驗收矩陣](requirements/acceptance.md)確認尚未驗證的範圍，不將選驗項目當成已通過。
4. 向使用者確認誰可授權推送 `github.com/kywk/rudy`，以及 Corgi 與 LLM Gateway 的聯絡窗口。儲存庫沒有記錄這些聯絡資訊。

弱點修正優先於功能更新。發現弱點時，不在公開提交說明可利用的細節，修正版發布並通知消費端後再補充。
