// Package rudytest 提供三種來源的本機模擬服務與故障案例，供消費端的測試匯入。
// 只使用合成資料，不需要真實帳號、金鑰或外部網路。正式程式不應匯入本套件。
package rudytest

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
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
	Keys             Operation = "keys" // Corgi 簽章公鑰，不核對憑證。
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
type Server struct {
	tb      testing.TB
	http    *httptest.Server
	base    string
	done    chan struct{}
	source  func() rudy.Source
	service service

	mu       sync.Mutex // 也保護各服務的狀態，寫出回覆時不可持有。
	revoked  bool
	faults   map[Operation][]Fault
	requests []Request
}

// service 是單一協定的行為。
type service interface {
	classify(*exchange)  // 設定 op 與處理所需的欄位，不改變服務狀態。
	fail(*exchange, int) // 依協定回覆指定的 HTTP 錯誤。
	serve(*exchange)
}

const (
	credential    = "rudytest-credential"
	credentialRef = "rudytest"
)

func newServer(tb testing.TB) *Server {
	s := &Server{tb: tb, done: make(chan struct{}), faults: make(map[Operation][]Fault)}
	s.http = httptest.NewUnstartedServer(http.HandlerFunc(s.handle))
	s.base = "http://" + s.http.Listener.Addr().String()
	// 連線重用時，net/http 會在斷線後自行重送唯讀請求，請求次數就不準確。
	s.http.Config.SetKeepAlivesEnabled(false)
	return s
}

func (s *Server) run(service service, source func() rudy.Source) {
	s.service, s.source = service, source
	s.http.Start()
	s.tb.Cleanup(func() {
		close(s.done)
		s.http.CloseClientConnections()
		s.http.Close()
	})
}

func (s *Server) newSource(kind rudy.SourceKind, path string) rudy.Source {
	return rudy.Source{ID: "rudytest-" + string(kind), Version: "1", Kind: kind, Endpoint: s.base + path, CredentialRef: credentialRef,
		Network: rudy.NetworkPolicy{PrivateHTTPEndpoints: []string{s.base + path}},
		Runtime: rudy.Runtime{Credentials: rudy.MemoryResolver{credentialRef: credential}}}
}

// Source 回傳可直接使用的來源設定，含連線核准與合成憑證。
// 每次回傳獨立副本，測試可自行修改。
func (s *Server) Source() rudy.Source { return s.source() }

// Fail 讓指定操作接下來的請求依序發生故障，每個 Fault 用於一次請求，用完後恢復正常。
func (s *Server) Fail(op Operation, faults ...Fault) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.faults[op] = append(s.faults[op], faults...)
}

// Revoke 撤銷合成憑證，之後需要憑證的請求均回 401，直到呼叫 Restore。
func (s *Server) Revoke() { s.setRevoked(true) }

// Restore 恢復合成憑證。
func (s *Server) Restore() { s.setRevoked(false) }

func (s *Server) setRevoked(revoked bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.revoked = revoked
}

// Count 回傳收到指定操作的次數，含故障與被拒的請求。
func (s *Server) Count(op Operation) int { return len(s.Requests(op)) }

// Requests 依收到順序回傳請求副本。未指定操作時回傳全部。
func (s *Server) Requests(ops ...Operation) []Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	var found []Request
	for _, r := range s.requests {
		if len(ops) == 0 || slices.Contains(ops, r.Operation) {
			r.Header, r.Body = r.Header.Clone(), bytes.Clone(r.Body)
			found = append(found, r)
		}
	}
	return found
}

func (s *Server) handle(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(r.Body)
	x := &exchange{Request: r, w: w, body: body, op: Other}
	s.service.classify(x)
	fault, allowed := s.admit(x)
	switch {
	case err != nil:
		panic(http.ErrAbortHandler)
	case !allowed:
		w.Header().Set("WWW-Authenticate", "Bearer")
		s.service.fail(x, http.StatusUnauthorized)
	case fault.kind == faultNone, fault.kind == faultLose, fault.kind == faultInterrupt:
		x.fault = fault
		s.service.serve(x)
	default:
		s.inject(x, fault)
	}
}

// admit 記錄請求並核對憑證，通過後才取用排定的故障。
func (s *Server) admit(x *exchange) (Fault, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.requests = append(s.requests, Request{x.op, x.Method, x.URL.RequestURI(), x.Header.Clone(), bytes.Clone(x.body)})
	if x.op != Keys && (s.revoked || x.Header.Get("Authorization") != "Bearer "+credential) {
		return Fault{}, false
	}
	queue := s.faults[x.op]
	if len(queue) == 0 {
		return Fault{}, true
	}
	s.faults[x.op] = queue[1:]
	return queue[0], true
}
