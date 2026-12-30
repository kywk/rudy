# 直連模型

共用機制見[設計總覽](../design.md)，使用方式見[呼叫契約](../../consumer-contract.md#直連模型)。

公開介面見 [model.go](../../../model/model.go) 與 [client.go](../../../model/client.go)。

- **能力**　OpenAI 相容端點沒有可靠的能力查詢。消費端在 `Source.Capabilities` 宣告，未宣告而請求需要時，在取得憑證與連線前回 `UnsupportedCapability`、`not_sent`。`OutputSchema` 需要 `json_schema`，圖片需要 `image_input`，PDF 需要 `file_input`，工具或含工具內容的先前輪次需要 `tools`，`Stream` 需要 `streaming`。其他附件類型及非空 `Metadata` 一律拒絕，不略過。
- **輸入**　`Instruction` 對應 system 訊息或 `instructions`，可省略。`Input` 的文字與 JSON 擇一，兩者皆有、皆無或 JSON 無效時回 `InvalidRequest`、`not_sent`。JSON 以原文作為文字送出。Responses 固定 `store: false`，不倚賴來源保存對話。
- **狀態**　取得連線前失敗為 `not_sent`。4xx 及 501 為 `rejected`，408 除外。連線後中斷、逾時、取消，以及 408、其餘 5xx、無法解析的 2xx 均為 `unknown`，錯誤同時符合原分類與 `UnknownOutcome`。唯一例外是呼叫端取消，需同時符合 `context.Canceled` 與 `UnknownOutcome`。推論一律至多送一次。
- **完成**　正常結束、工具要求及模型拒答為 `completed`。拒答寫入 `Refusal`，error 為 nil。長度截斷或內容過濾為 `failed`，保留部分內容並回 `InvalidResponse`，`SourceCode` 分別為 `max_output_tokens`、`content_filter`。Responses 的 `failed` 狀態為 `failed`，錯誤依來源代碼分類，無法對應時為 `Unavailable`。
- **輸出**　`RawOutput` 保留收到的回覆 JSON 原始位元組。要求 `OutputSchema` 時 `Data` 為解析後的 JSON，不是有效 JSON 則保留 `completed` 並回 `InvalidResponse`。結構驗證見 [結構驗證](runner.md#結構驗證)。來源未提供的用量保留未知，不填零。
- **連線檢查與探索**　兩者只對 `GET {端點}/models` 送出請求，套用唯讀重試。404、405、501 為 `UnsupportedCapability`，不改用推論。`Probe` 才會送出一次最小推論。
- **串流**　文字與工具片段依序交給回呼，工具片段以 `Index` 串接。重組後的 `Response` 與一般請求同義。缺少終止事件、中斷、閒置逾時與回呼失敗時保留已收到的內容，狀態為 `unknown`，錯誤符合 `UnknownOutcome`。沒有終止事件的正常 EOF 為 `InvalidResponse`。回呼的錯誤可用 `errors.Is` 辨識。推論期限為整體上限，閒置另計。
- **事件**　每筆 SSE JSON 至少產生一個事件，`Raw` 為該筆 JSON 原文，`ProtocolEvent` 為 SSE 事件名稱或 Responses 的 `type`。文字為 `text_delta`，工具為 `tool_call_delta`，最終用量為 `usage`，其餘（含拒答片段、角色、推理）為 `protocol`。一筆含多種內容時依文字、工具、用量排序，共用 `Raw`。事件都帶入 `RequestID`。`onEvent` 為 nil 時仍以串流送件並重組結果。
- **工具片段**　`ToolCall` 的 `Index` 採來源索引（Chat 的 `index`、Responses 的 `output_index`），`ID` 為回傳結果時使用的呼叫識別碼。識別碼與名稱在首次取得時提供，參數依序串接即為完整原文。結果依 `Index` 排列，不執行工具、不送出下一輪。
- **終止判斷**　Chat 以 `finish_reason` 為終止，之後的用量片段仍要讀取，`[DONE]` 可省略。Chat 送出 `stream_options.include_usage`。Responses 以 `response.completed`、`response.incomplete`、`response.failed` 為終止，以其中的完整回覆為準，缺少輸出時採已收到的片段。已取得終止事件後的回呼失敗或斷線不改寫已確認的狀態，仍回傳錯誤。
- **來源錯誤事件**　串流中的錯誤事件為 `failed`，依來源代碼分類，保留已收到的內容。`RawOutput` 在 Responses 為終止事件的回覆 JSON 原文，Chat 串流沒有單一原件，保留空值。
- **附件檔名**　未命名的 PDF 以 `document.pdf` 送出，因為協定必填。
- **試跑**　輸入固定為文字 `ping`，不限制輸出 Token。
- **片段重組**　文字、拒答與工具參數各以緩衝累加，不可每段重新串接字串，否則長回覆的耗時與記憶體隨長度平方增加。

## 已知限制

- 工具片段缺少索引、結束原因無法辨識時回報 `unknown`，不猜測。
- `store: false` 下回放工具輪次時不附推理項目。
