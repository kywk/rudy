package a2a

import (
	"encoding/json"
	"net/http"

	"github.com/kywk/rudy"
)

// 以下入口供使用其他 SDK 的管道共用 HTTP+JSON 的編碼、解析與錯誤分類。

// EncodeSend 編碼送件內容。req 須先通過 Validate。
func EncodeSend(req rudy.Request) (map[string]json.RawMessage, error) {
	raw, err := json.Marshal(sendRequest("", req))
	if err != nil {
		return nil, rudy.InvalidRequest
	}
	var out map[string]json.RawMessage
	return out, json.Unmarshal(raw, &out)
}

// DecodeReply 解析送件回覆。第二個回傳值為 false 時表示格式不符，結果仍保留已確認的部分。
func DecodeReply(payload []byte) (rudy.Result, bool) { return decodeReply(payload) }

// DecodeTask 解析任務，回傳值同 DecodeReply。
func DecodeTask(raw []byte) (rudy.Result, bool) { return decodeTask(raw) }

// HTTPError 以本文的 A2A 原因代碼分類，本文沒有原因代碼時回傳 nil。
func HTTPError(status int, header http.Header, body []byte) *rudy.Error {
	if restReason(body) == "" {
		return nil
	}
	return (&exchange{status: status, header: header, body: body}).httpError(rudy.A2AHTTPJSON)
}

// Fault 分類成功回應或事件中的錯誤物件，沒有時錯誤為 nil。
func Fault(status int, header http.Header, body []byte) (rudy.Status, error) {
	return (&exchange{status: status, header: header}).restFault(body)
}

// Assembly 以相同規則彙整其他管道收到的事件。
type Assembly struct{ assembly }

// NewAssembly 的 base 為開始前已確認的結果。
func NewAssembly(base rudy.Result) *Assembly { return &Assembly{assembly{base: base}} }

// Apply 併入一筆事件原文。回傳 false 時該筆事件不得交付。
func (a *Assembly) Apply(raw []byte) (rudy.Event, bool) { return a.apply(raw) }
