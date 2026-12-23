package rudytest_test

import (
	"encoding/base64"
	"net/http"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/kywk/rudy/rudytest"
)

const (
	receipt  = "https://corgi.internal/ext/receipt/v1"
	recovery = "https://corgi.internal/ext/recovery/v1"
	stop     = "https://corgi.internal/ext/stop/v1"
	target   = "/v1/projects/project-1/agents/summary"
)

type corgiClient struct {
	t      *testing.T
	server *rudytest.Corgi
}

// do 送出一次請求，want 為狀態碼，之後逐一核對本文須包含的內容。
func (c corgiClient) do(method, path, body string, header map[string]string, want int, contains ...string) (string, http.Header) {
	c.t.Helper()
	source := c.server.Source()
	req, err := http.NewRequest(method, source.Endpoint+path, strings.NewReader(body))
	if err != nil {
		c.t.Fatal(err)
	}
	value, _ := source.Runtime.Credentials.Resolve(c.t.Context(), source.CredentialRef)
	req.Header.Set("Authorization", "Bearer "+value)
	for name, value := range header {
		req.Header.Set(name, value)
	}
	w, err := http.DefaultClient.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer w.Body.Close()
	raw := new(strings.Builder)
	if err := w.Write(raw); err != nil {
		c.t.Fatal(err)
	}
	_, text, _ := strings.Cut(raw.String(), "\r\n\r\n")
	if w.StatusCode != want {
		c.t.Fatalf("%s %s: %d, want %d: %s", method, path, w.StatusCode, want, text)
	}
	for _, part := range contains {
		if !strings.Contains(text, part) {
			c.t.Fatalf("%s %s: %s does not contain %s", method, path, text, part)
		}
	}
	return text, w.Header
}

func message(id, input string, immediate bool) string {
	configuration := ""
	if immediate {
		configuration = `,"configuration":{"returnImmediately":true}`
	}
	return `{"message":{"messageId":"` + id + `","role":"ROLE_USER","parts":[{"data":` + input + `}]}` + configuration + `}`
}

func TestCorgiTasks(t *testing.T) {
	server := rudytest.NewCorgi(t)
	c := corgiClient{t, server}
	negotiated := map[string]string{"A2A-Extensions": receipt}
	server.Reply(rudytest.CorgiReply{TaskReply: rudytest.TaskReply{Data: []byte(`{ "b": 9007199254740993, "a": 1 }`)}},
		rudytest.CorgiReply{TaskReply: rudytest.TaskReply{State: "TASK_STATE_FAILED", Text: "無成果"}})

	sent, _ := c.do("POST", target+"/http/v1/message:send", message("m1", `{"x":1,"y":2}`, true), negotiated, 200, `"id":"task-1"`, "TASK_STATE_SUBMITTED")
	if strings.Contains(sent, "artifacts") || strings.Contains(sent, receipt) {
		t.Fatal(sent)
	}
	c.do("GET", target+"/http/v1/tasks/task-1", "", negotiated, 200, `"data":{"a":1,"b":9007199254740993}`, receipt, "TASK_STATE_COMPLETED")
	if plain, _ := c.do("GET", target+"/http/v1/tasks/task-1", "", nil, 200, "artifacts"); strings.Contains(plain, receipt) {
		t.Fatal(plain)
	}
	// 相同內容不受鍵順序影響，內容不同則衝突，兩者都不建立任務。
	c.do("POST", target+"/http/v1/message:send", message("m1", `{"y":2,"x":1}`, false), nil, 200, `"id":"task-1"`, "TASK_STATE_COMPLETED")
	c.do("POST", target+"/http/v1/message:send", message("m1", `{"x":2}`, false), nil, 400, `"reason":"idempotency_conflict"`, "INVALID_PARAMS")
	if failed, _ := c.do("POST", target+"/http/v1/message:send", message("m2", `1`, false), negotiated, 200, "TASK_STATE_FAILED"); strings.Contains(failed, "artifacts") || strings.Contains(failed, "metadata") {
		t.Fatal(failed)
	}
	if ids := server.TaskIDs(); !slices.Equal(ids, []string{"task-1", "task-2"}) {
		t.Fatal(ids)
	}
	c.do("GET", target+"/http/v1/tasks/task-9", "", nil, 404, "TASK_NOT_FOUND")
	c.do("POST", target+"/http/v1/tasks/task-1:cancel", "{}", nil, 400, "TASK_NOT_CANCELABLE")
	c.do("POST", target+"/http/v1/tasks/task-1:subscribe", "{}", map[string]string{"Accept": "text/event-stream"}, 200, `data: {"error"`, "UNSUPPORTED_OPERATION")
	c.do("GET", "/v1/projects/project-9/agents", "", nil, 403, `"title":"Forbidden"`)
}

func TestCorgiPauseLookupAndStop(t *testing.T) {
	server := rudytest.NewCorgi(t)
	c := corgiClient{t, server}
	server.Reply(rudytest.CorgiReply{TaskReply: rudytest.TaskReply{Working: 5}})
	_, listed := c.do("GET", "/v1/projects/project-1/agents", "", nil, 200, `"status":"available"`)
	unchanged := map[string]string{"If-None-Match": listed.Get("ETag")}
	c.do("GET", "/v1/projects/project-1/agents", "", unchanged, 304)
	c.do("POST", target+"/http/v1/message:send", message("訊息", `1`, false), nil, 200, "TASK_STATE_WORKING")
	server.Pause()
	c.do("GET", "/v1/projects/project-1/agents", "", unchanged, 200, `"status":"paused"`)
	c.do("GET", target+"/.well-known/agent-card.json", "", nil, 404)
	c.do("POST", target+"/http/v1/message:send", message("m2", `1`, false), nil, 403, "UNAUTHORIZED")

	find := func(id string) map[string]string {
		return map[string]string{"A2A-Extensions": recovery, "Corgi-Message-Id": base64.RawURLEncoding.EncodeToString([]byte(id))}
	}
	path := target + "/http/v1/tasks?pageSize=1"
	if _, header := c.do("GET", path, "", find("訊息"), 200, `"id":"task-1"`); header.Get("Corgi-Lookup") != "found" || header.Get("A2A-Extensions") != recovery {
		t.Fatal(header)
	}
	if _, header := c.do("GET", path, "", find("m2"), 200, `"tasks":[]`); header.Get("Corgi-Lookup") != "unknown" {
		t.Fatal(header)
	}
	c.do("GET", target+"/http/v1/tasks?pageSize=2", "", find("m2"), 400)
	c.do("GET", path, "", map[string]string{"A2A-Extensions": recovery}, 400)

	if canceled, _ := c.do("POST", target+"/http/v1/tasks/task-1:cancel", "{}", nil, 200, "TASK_STATE_CANCELED"); strings.Contains(canceled, stop) {
		t.Fatal(canceled)
	}
	if got, _ := c.do("GET", target+"/http/v1/tasks/task-1", "", nil, 200, stop, "canceledAtMs"); strings.Contains(got, "stoppedAtMs") {
		t.Fatal(got)
	}
	server.ConfirmStop("task-1", false)
	if got, _ := c.do("GET", target+"/http/v1/tasks/task-1", "", nil, 200, "stoppedAtMs"); strings.Contains(got, "releasedAtMs") {
		t.Fatal(got)
	}
	server.ConfirmStop("task-1", true)
	c.do("GET", path, "", find("訊息"), 200, "releasedAtMs")

	server.Resume()
	server.Reply(rudytest.CorgiReply{TaskReply: rudytest.TaskReply{State: "TASK_STATE_CANCELED"}})
	c.do("POST", target+"/http/v1/message:send", message("m3", `1`, false), nil, 200, "TASK_STATE_CANCELED")
	server.ConfirmStop("task-2", true)
	c.do("GET", target+"/http/v1/tasks/task-2", "", nil, 200, "releasedAtMs")

	server.Revoke()
	c.do("GET", target+"/http/v1/tasks/task-1", "", nil, 401, `"title":"Unauthorized"`)
	c.do("GET", "/v1/.well-known/jwks.json", "", nil, 200, `"kty":"OKP"`)
}

func TestCorgiSubprojects(t *testing.T) {
	server := rudytest.NewCorgi(t)
	c := corgiClient{t, server}
	path := "/v1/projects/project-1/subprojects"
	body := `{"externalProjectId":"ws-1","name":"工作區"}`
	key := func(value string) map[string]string { return map[string]string{"Idempotency-Key": value} }
	c.do("POST", path, body, nil, 400)
	c.do("POST", path, body, key("k1"), 201, `"id":"project-2"`)
	c.do("POST", path, body, key("k1"), 200, `"id":"project-2"`)
	c.do("POST", path, `{"externalProjectId":"ws-2","name":"工作區"}`, key("k1"), 409)
	c.do("POST", path, body, key("k2"), 409)
	c.do("POST", path, `{"externalProjectId":"ws-2","name":"二"}`, key("k2"), 201)
	if got, _ := c.do("GET", path+"?externalProjectId=ws-1", "", nil, 200, "project-2", `"nextCursor":null`); strings.Contains(got, "project-3") {
		t.Fatal(got)
	}
	c.do("GET", path+"?limit=1", "", nil, 200, `"nextCursor":"1"`)
	c.do("GET", path+"?limit=1&cursor=1", "", nil, 200, "project-3", `"nextCursor":null`)
	c.do("GET", path+"/project-2", "", nil, 200, `"agents":[`)
	c.do("GET", path+"/project-9", "", nil, 404)
	c.do("POST", "/v1/projects/project-2/subprojects", body, key("k3"), 403)

	// 防重與查件以專案區分。
	c.do("POST", "/v1/projects/project-2/agents/summary/http/v1/message:send", message("m1", `1`, false), nil, 200, "task-1")
	c.do("POST", target+"/http/v1/message:send", message("m1", `2`, false), nil, 200, "task-2")
	c.do("GET", target+"/http/v1/tasks/task-1", "", nil, 404)
	if got := server.Subprojects(); len(got) != 2 || got[0] != (rudytest.Subproject{ProjectID: "project-2", ExternalProjectID: "ws-1", Name: "工作區"}) {
		t.Fatalf("%+v", got)
	}
}

// failingTB 只攔截失敗，其餘沿用原測試。
type failingTB struct {
	testing.TB
	failures int
}

func (f *failingTB) Helper()      {}
func (f *failingTB) Fatal(...any) { f.failures++; runtime.Goexit() }

func TestCorgiRejectsUnsupportedReplies(t *testing.T) {
	tb := &failingTB{TB: t}
	corgi := rudytest.NewCorgi(tb)
	for i, reply := range []rudytest.TaskReply{{Message: "不支援"}, {Data: []byte("{")}} {
		done := make(chan struct{})
		go func() { defer close(done); corgi.Reply(rudytest.CorgiReply{TaskReply: reply}) }()
		if <-done; tb.failures != i+1 {
			t.Errorf("accepted %+v", reply)
		}
	}
}
