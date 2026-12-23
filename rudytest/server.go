// Package rudytest 提供三種來源的本機模擬服務與故障案例，供消費端的測試匯入。
// 只使用合成資料，不需要真實帳號、金鑰或外部網路。正式程式不應匯入本套件。
package rudytest

import (
	"net/http"
	"testing"

	"github.com/kywk/rudy"
)

// Operation 是模擬服務收到的請求種類，與傳輸繫結無關。
type Operation string

const (
	Models    Operation = "models"    // 模型清單。
	Inference Operation = "inference" // 一般或串流推論。

	Card      Operation = "card" // Agent 名片。
	Send      Operation = "send"
	Stream    Operation = "stream"
	Get       Operation = "get"
	Subscribe Operation = "subscribe"
	Cancel    Operation = "cancel"

	Lookup           Operation = "lookup" // Corgi 依訊息識別碼查回。
	ListAgents       Operation = "list_agents"
	GetAgent         Operation = "get_agent"
	Keys             Operation = "keys" // Corgi 簽章公鑰。
	ListSubprojects  Operation = "list_subprojects"
	GetSubproject    Operation = "get_subproject"
	CreateSubproject Operation = "create_subproject"

	Other Operation = "other" // 未支援的請求，一律回 404。
)

// Request 是收到的一次請求。通過 Source 送出的憑證只有合成值。
type Request struct {
	Operation Operation
	Method    string
	Path      string // 跳脫後的路徑與查詢字串。
	Header    http.Header
	Body      []byte
}

// Server 是三種模擬服務共用的控制介面，可並行使用。測試結束時自動關閉。
type Server struct{}

// Source 回傳可直接使用的來源設定，含連線核准與合成憑證。
// 每次回傳獨立副本，測試可自行修改。
func (s *Server) Source() rudy.Source { return rudy.Source{} }

// Fail 讓指定操作接下來的請求依序發生故障，每個 Fault 用於一次請求，用完後恢復正常。
func (s *Server) Fail(op Operation, faults ...Fault) {}

// Revoke 撤銷合成憑證，之後的請求均回 401，直到呼叫 Restore。
func (s *Server) Revoke() {}

// Restore 恢復合成憑證。
func (s *Server) Restore() {}

// Count 回傳收到指定操作的次數，含故障與被拒的請求。
func (s *Server) Count(op Operation) int { return 0 }

// Requests 依收到順序回傳請求副本。未指定操作時回傳全部。
func (s *Server) Requests(ops ...Operation) []Request { return nil }

func start(tb testing.TB) *Server {
	tb.Helper()
	tb.Fatal("rudytest: not implemented")
	return nil
}
