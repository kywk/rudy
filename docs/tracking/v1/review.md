# RU-27 v1.0.0 相容性審查

2026-12-25 完成，對象 `bc5adcb`，產品程式與 `v0.1.2` 相同。公開介面由 Claude Opus 5.6 審查，證據與文件由 Claude Sonnet 5.6 查核，PM 核對程式並重跑測試。

**結論：尚不能發布 `v1.0.0`。** 功能案例沒有失敗，公開介面不需重做。A28 未通過，因為沒有寫明相容範圍，也沒有介面與格式的比對基準。A26 是否足以支持 `v1` 需使用者認定。

## 測試結果

| 檢查 | 結果 |
| --- | --- |
| macOS arm64，Go 1.26.12 整包競態、`vet`、相依整理、弱點檢查 | 通過，26 個套件 |
| macOS arm64，Go 1.26.0 與 1.27.5 整包測試，1.27.5 弱點檢查 | 通過，各 26 個套件 |
| Linux arm64 容器，Go 1.26.12 整包競態與 `vet`，Go 1.27.5 整包測試 | 通過，各 26 個套件。這是首次在 Linux 執行，amd64 未驗 |
| `v0.1.0`、`v0.1.1`、本提交互讀任務紀錄並查件 | 27 組全部通過 |
| 公開模組 `v0.1.2` 執行 `examples/` 與契約文件的主要片段 | 通過，使用合成端點 |

A01～A23、A25、A27 有證據支持。A15 的「別名暫停後仍可取消」只有探針證據，要補測試。A18 的「估算」目前沒有公開操作會產生，要在文件說明。

## 發布前必須完成

| 編號 | 缺口 | 負責 |
| --- | --- | --- |
| G1 | 在[發布規範](../../release.md)寫明相容範圍：Go 介面、錯誤與原因代碼、`Metadata` 鍵、Corgi `Target.Endpoint` 格式、`Target` 與 `TaskRecord` 可用 `==` 比較、既有方法不加可變參數、列舉只增不改、最低 Go 版本 | Rudy |
| G2 | `Source`、`TaskRecord`、`Result` 的 JSON 鍵等於 Go 欄位名稱，期限為奈秒整數。寫入文件並加固定樣本測試 | Rudy |
| G3 | 以介面清單作為發布比對基準。現況見 [api-v0.1.2.txt](api-v0.1.2.txt)，介面調整後重新產生 | Rudy |
| G4 | 更新標籤內會固定的文件：README、`release.md`、`consumer-contract.md`、`operations.md`、變更紀錄與真實 Gateway 紀錄 | Rudy |
| G5 | 在同一個發布提交重跑 A01～A23、A25、A27，含真實 Gateway 與兩個消費端 | Rudy 與消費端 |

## 建議在 v1 前調整的介面

`v1` 後再改會破壞相容或改變行為。依原始碼搜尋，Bloodhound、Whippet、Airedale 都沒有使用會移除或改型別的部分。

| 編號 | 現況 | 建議 |
| --- | --- | --- |
| C1 | `Network.MaxResponseBytes` 不填時不限制，異常來源可耗盡記憶體 | 預設 32 MiB，`-1` 表示不限制 |
| C2 | `RunOptions.RemoteDeadline` 沒有來源支援，非零即拒絕 | 移除，日後有來源支援再加回 |
| C3 | `Runtime.Transport` 型別為 `http.RoundTripper`，實際只接受 `*http.Transport` | 型別改為 `*http.Transport` |
| C4 | `corgi` 重複匯出五個 `Reason*` 常數 | 只保留根套件的常數 |
| C5 | 外部 Agent 送件即完成但省略成果時，`Run` 回報成功與空白成果 | 查件一次，不重送 |

有不相容變更時先發布 `v0.2.0`，讓消費端回歸後再定版。

## 需使用者決定

1. 是否採用 C1～C5。
2. Whippet 只合入 `develop`，預設分支 `main` 尚無 Rudy。是否視為正式導入。
3. Bloodhound 的 `main` 仍使用候選版 `50e0443`。是否要求先升級到正式版本。
4. Corgi Go SDK 仍為 v0。是否請 Corgi 承諾 Rudy 使用的部分維持相容，或先發布 SDK v1。

## 不阻擋 v1

- Airedale 需要的送件前回呼與「送件後不補查」，可在 `v1` 後以新方法相容新增。
- 真實付費模型與第三方 Agent 屬選驗。
- 消費端部署、實際站台與升級工具的子模組、LFS、私有代理支援，沿用各階段紀錄。
- 降回 `v0.1.0` 時會忽略設定中的 `PinnedAddress`，IP 限制會失效。須先停用該來源。
