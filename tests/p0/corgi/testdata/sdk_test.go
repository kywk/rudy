package corgi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
)

type localTransport func(*http.Request) (*http.Response, error)

func (f localTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func sampleClient(f localTransport) (*Client, Agent) {
	const base = "https://gateway.example.invalid"
	c := NewClient(base, "synthetic")
	c.HTTPClient = &http.Client{Transport: f}
	return c, Agent{Alias: "notes", CardURL: base + "/v1/projects/p/agents/notes/.well-known/agent-card.json"}
}

func reply(body string) (*http.Response, error) {
	return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}, nil
}

func TestRudyData(t *testing.T) {
	const data = `{"quantity":9007199254740993}`
	const task = `{"id":"job","artifacts":[{"parts":[{"data":` + data + `}]}]}`
	c, a := sampleClient(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/v1/projects/p/agents/notes/http/v1/tasks/job":
			return reply(task)
		case "/v1/projects/p/agents/notes/http/v1/message:send":
			return reply(`{"task":` + task + `}`)
		case "/v1/projects/p/agents/notes/http/v1/message:stream":
			return reply("data: {\"task\":" + task + "}\n\n")
		default:
			return nil, errors.New("非預期請求")
		}
	})
	ctx := context.Background()
	check := func(name string, obj Object, err error) {
		t.Helper()
		raw, e := json.Marshal(obj)
		if err != nil || e != nil || !strings.Contains(string(raw), `"quantity":9007199254740992`) {
			t.Fatalf("%s 請重核原始資料保留行為，%v", name, err)
		}
	}
	result, err := c.SendMessage(ctx, a, Object{})
	check("送件", result, err)
	got, err := c.GetTask(ctx, a, "job")
	check("查件", got, err)
	stream, err := c.StreamMessage(ctx, a, Object{})
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	event, err := stream.Next()
	check("串流", event, err)
}

func TestRudyCardAndTransport(t *testing.T) {
	calls := 0
	c, a := sampleClient(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.URL.Path == "/v1/projects/p/agents/notes/.well-known/agent-card.json" {
			return reply(`{"capabilities":{"extensions":[{"uri":"` + recoveryURI + `","params":{"lookupByMessageId":true,"retention":"taskLifetime"}}]}}`)
		}
		if r.Method != "POST" || !strings.HasSuffix(r.URL.Path, "/message:send") {
			return nil, errors.New("非預期請求")
		}
		res, _ := reply("{}")
		res.StatusCode = 429
		res.Header.Set("Retry-After", "10")
		return res, nil
	})
	ctx := context.Background()
	other := Agent{Alias: a.Alias, CardURL: strings.Replace(a.CardURL, "gateway.", "other.", 1)}
	if _, err := c.SupportsRecovery(ctx, other); err == nil || calls != 0 {
		t.Fatal("跨來源名片未拒絕")
	}
	if ok, err := c.SupportsRecovery(ctx, a); err != nil || !ok || calls != 1 {
		t.Fatal("請重核無簽章名片處理", err)
	}
	_, err := c.SendMessage(ctx, a, Object{})
	var detail *ProblemDetail
	if !errors.As(err, &detail) || detail.Status != 429 || calls != 2 {
		t.Fatal("429 計數不符", err, calls)
	}
	encoded, e := json.Marshal(detail)
	if e != nil || strings.Contains(string(encoded), "10") {
		t.Fatal("請重核 Retry-After")
	}
}

func TestRudySubproject(t *testing.T) {
	creates, queries := 0, 0
	c, _ := sampleClient(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path != "/v1/projects/p/subprojects" {
			return nil, errors.New("非預期路徑")
		}
		switch r.Method {
		case "POST":
			creates++
			if r.Header.Get("Idempotency-Key") != "once" {
				t.Fatal("未帶原鍵")
			}
			return nil, io.ErrUnexpectedEOF
		case "GET":
			queries++
			if r.URL.Query().Get("externalProjectId") != "ext" {
				t.Fatal("查詢鍵不符")
			}
			return reply(`{"subprojects":[{"id":"new","parentProjectId":"p","externalProjectId":"ext"}],"nextCursor":null}`)
		}
		return nil, errors.New("非預期請求")
	})
	ctx := context.Background()
	if _, err := c.CreateSubproject(ctx, "p", "ext", "child", ""); err == nil || creates != 0 {
		t.Fatal("缺鍵仍送件")
	}
	if _, err := c.CreateSubproject(ctx, "p", "ext", "child", "once"); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatal(err)
	}
	list, err := c.ListSubprojects(ctx, "p", map[string][]string{"externalProjectId": {"ext"}})
	children, _ := list["subprojects"].([]any)
	if err != nil || creates != 1 || queries != 1 || len(children) != 1 {
		t.Fatal("建案後依外部識別碼查回失敗", err)
	}
	child, _ := children[0].(map[string]any)
	if child["id"] != "new" || child["parentProjectId"] != "p" || child["externalProjectId"] != "ext" {
		t.Fatal("查回子案身分不符")
	}
}
