# RU-03 官方 SDK 來源與建案重送反例

2026-12-23，PM 獨立驗收。環境見[開工基準](baseline.md)。下列證據補充 [Corgi 對照](corgi.md)的 A13、A21，並為 RU-06、07、13、14 保留 A05、A14 反例。

## 可取得的內容

Corgi Go SDK 是獨立模組。本機 origin 的儲存庫路徑與模組宣告不同。唯讀查詢 `git ls-remote --tags origin 'refs/tags/sdks/go/*'` 成功，回傳 0 筆。本次使用僅在子程序生效的 Git URL 映射，限制只能讀取本機 Git 物件。未確認公用 Proxy、外部鏡像或發布服務能直接取得此版本。

首次從空快取執行 `go mod download -json` 取得提交 `7d288704` 的 SDK，Go 解析為 `v0.0.0-20261222222637-7d288704fddd`。下列校驗碼由本機固定提交產生，另在 Go 1.26.12 以獨立消費端的 go.sum 核對並執行 `go mod verify` 通過。未向公開校驗服務提交查詢。

| 項目 | 實測值 |
| --- | --- |
| sdks/go Git 子樹 | `51c592dae3144abf7e0edc851831dfa240321d9e` |
| 模組 | `h1:bnpE9KYXj2hG6dvCnx6nj/5/+VyMGzWsr4Wj40awEZk=` |
| go.mod | `h1:RC6LxQdshiQd7HJt12PTHHBaI70bHoDIjKQenkx5c2s=` |

## 斷線反例

從 Rudy 隔離工作樹執行，指定已安裝的工具鏈及含固定提交的 Corgi 儲存庫。每次重播使用新批號。

```sh
PATH="$HOME/go/pkg/mod/golang.org/toolchain@v0.0.1-go1.26.12.darwin-arm64/bin:$PATH" \
  bash scripts/isolated.sh RU-03 replay-sdk env GOFLAGS=-race bash tests/p0/sdk-source/check.sh "$HOME/kywk/project/corgi"
```

[重播腳本](https://github.com/kywk/rudy/blob/v0.2.0/tests/p0/sdk-source/check.sh)以獨立模組取得原版 SDK 後離線執行[斷線測試](../../../tests/ru13/testdata/replay_test.go)。先用 GET 建立可重用的 HTTP/1.1 連線，合成伺服器收完整個第一筆 POST 後立即斷線。兩次呼叫分別使用全新的伺服器。

| 只呼叫一次的操作 | 收到的 POST | SDK 結果 |
| --- | --- | --- |
| CreateSubproject，固定冪等鍵 | 2 | 第二次回應成功，呼叫端未見錯誤 |
| SendMessage，無冪等鍵 | 1 | 回傳錯誤，受理情況不明 |

基準測試通過表示重現舊行為。計數反映實際請求，無法據此判定建立了兩筆資料。Go 1.26.12 的 `net/http` 在重用連線讀取失敗時，可能重播含 Idempotency-Key 且可重建本文的請求。SDK 的 `client.go` 用 bytes.Buffer 建立請求。僅關閉 SDK 重試迴圈仍不足以滿足 Q21、Q31。

RU-13 應在上游保留冪等鍵並防止隱式重送，補同條件的單次送出測試。RU-06、07 要在實際傳輸層查核次數。RU-14 遺失回覆時應以原母案與 externalProjectId 查回，無法確認唯一結果就保留未確認。正式固定 SDK 前，還須交付不依賴本機映射的版本來源和校驗資訊。
