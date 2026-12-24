package corgi_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kywk/rudy"
	"github.com/kywk/rudy/corgi"
	"github.com/kywk/rudy/rudytest"
)

func TestSubprojectResolution(t *testing.T) {
	t.Parallel()
	server := rudytest.NewCorgi(t)
	c := newClient(t, childSource(server.Source()))

	// 找不到時不查目錄或名片，也不改用母專案。
	_, err := c.Discover(t.Context())
	wantCode(t, err, rudy.InvalidRequest, corgi.CodeSubprojectNotFound)
	_, err = c.Resolve(t.Context())
	wantCode(t, err, rudy.InvalidRequest, corgi.CodeSubprojectNotFound)
	if _, found, err := c.FindSubproject(t.Context()); err != nil || found {
		t.Errorf("Find 查無：%v %v", found, err)
	}
	if n := len(server.Requests()); n != server.Count(rudytest.ListSubprojects) || n != 3 {
		t.Errorf("查無時只應各查找一次：%v", server.Requests())
	}

	made, err := c.EnsureSubproject(t.Context(), ensureReq)
	wanted := corgi.Subproject{ID: child, ParentID: parent, ExternalID: external, Name: secretName, Status: "AVAILABLE"}
	if err != nil || made != wanted {
		t.Fatalf("Ensure：%+v %v", made, err)
	}
	post := server.Requests(rudytest.CreateSubproject)
	var body map[string]string
	if len(post) != 1 || json.Unmarshal(post[0].Body, &body) != nil || body["externalProjectId"] != external ||
		body["name"] != secretName || post[0].Header.Get("Idempotency-Key") != "intent-1" {
		t.Fatalf("建立請求：%v", post)
	}
	// 已存在時沿用，名稱不同也不改名。
	again, err := c.EnsureSubproject(t.Context(), corgi.SubprojectRequest{Name: "另一名稱", IdempotencyKey: "intent-2"})
	if err != nil || again != wanted || server.Count(rudytest.CreateSubproject) != 1 {
		t.Errorf("再次 Ensure：%+v %v，建立 %d 次", again, err, server.Count(rudytest.CreateSubproject))
	}
	if got, found, err := c.FindSubproject(t.Context()); err != nil || !found || got != wanted {
		t.Errorf("Find：%+v %v %v", got, found, err)
	}

	before := len(server.Requests())
	for range 2 {
		d, err := c.Discover(t.Context())
		if err != nil || d.ProjectID != child {
			t.Fatalf("Discover：%+v %v", d, err)
		}
	}
	added := server.Requests()[before:]
	if len(added) != 4 {
		t.Fatalf("每次操作都先查找：%v", added)
	}
	for i := 0; i < 4; i += 2 {
		if added[i].Operation != rudytest.ListSubprojects || !strings.Contains(added[i].Path, "externalProjectId="+external) ||
			!strings.HasPrefix(added[i+1].Path, "/v1/projects/"+child+"/agents") {
			t.Errorf("順序或正式專案不符：%s → %s", added[i].Path, added[i+1].Path)
		}
	}
	r, err := c.Resolve(t.Context())
	if err != nil || r.Target.ProjectID != child {
		t.Errorf("Resolve 子專案：%+v %v", r.Target, err)
	}
}

func TestSubprojectStatus(t *testing.T) {
	t.Parallel()
	for status, code := range map[string]string{"ARCHIVED": corgi.CodeSubprojectArchived, "SUSPENDED": corgi.CodeSubprojectSuspended} {
		g := newGateway(t)
		g.existing(sub(child, parent, external, status))
		c := newClient(t, childSource(g.source()))
		_, err := c.Discover(t.Context())
		wantCode(t, err, rudy.Unavailable, code)
		_, err = c.Resolve(t.Context())
		wantCode(t, err, rudy.Unavailable, code)
		if len(g.requests()) != g.count(opSubs) || g.count(opSubs) != 2 {
			t.Errorf("%s 不應查目錄或名片，也不重試：%d 次", status, len(g.requests()))
		}
		got, found, err := c.FindSubproject(t.Context())
		if err != nil || !found || got.Status != status {
			t.Errorf("Find %s：%+v %v %v", status, got, found, err)
		}
		got, err = c.EnsureSubproject(t.Context(), ensureReq)
		if got.ID != child {
			t.Errorf("Ensure %s 應回傳該子專案：%+v", status, got)
		}
		if status == "ARCHIVED" {
			wantCode(t, err, rudy.InvalidRequest, corgi.CodeSubprojectArchived)
		} else if err != nil {
			t.Errorf("Ensure 停用子專案不附錯誤：%v", err)
		}
		if g.count(opCreate) != 0 {
			t.Errorf("%s 不可建立", status)
		}
	}
	g := newGateway(t)
	g.existing(sub(child, parent, external, "SYNTHETIC_NEW_STATE"))
	if _, err := newClient(t, childSource(g.source())).Resolve(t.Context()); err != nil {
		t.Errorf("其他狀態由發布別名決定：%v", err)
	}
}

func TestSubprojectOnFixedProject(t *testing.T) {
	t.Parallel()
	g := newGateway(t)
	creds := &counter{}
	source := g.source()
	source.Runtime.Credentials = creds
	c := newClient(t, source)
	_, found, err := c.FindSubproject(t.Context())
	want(t, err, rudy.InvalidRequest)
	_, err = c.EnsureSubproject(t.Context(), ensureReq)
	want(t, err, rudy.InvalidRequest)
	if found || len(g.requests()) != 0 {
		t.Errorf("應零連線：found=%v，請求 %d", found, len(g.requests()))
	}
}

func TestEnsureValidation(t *testing.T) {
	t.Parallel()
	g := newGateway(t)
	g.existing(okSub())
	c := newClient(t, childSource(g.source()))
	name, key := "n", "k"
	for label, req := range map[string]corgi.SubprojectRequest{
		"空名稱":      {Name: "", IdempotencyKey: key},
		"空白名稱":     {Name: " \t　 ", IdempotencyKey: key},
		"名稱 258":   {Name: strings.Repeat("甲", 86), IdempotencyKey: key},
		"空鍵":       {Name: name},
		"鍵 256":    {Name: name, IdempotencyKey: strings.Repeat("k", 256)},
		"鍵含空白":     {Name: name, IdempotencyKey: "a b"},
		"鍵含換行":     {Name: name, IdempotencyKey: "a\nb"},
		"鍵含 DEL":   {Name: name, IdempotencyKey: "a\x7f"},
		"鍵非 ASCII": {Name: name, IdempotencyKey: "鍵"},
	} {
		_, err := c.EnsureSubproject(t.Context(), req)
		if !errors.Is(err, rudy.InvalidRequest) {
			t.Errorf("%s：%v", label, err)
		}
	}
	if n := len(g.requests()); n != 0 {
		t.Errorf("無效請求送出 %d 次", n)
	}
	for _, req := range []corgi.SubprojectRequest{
		{Name: strings.Repeat("a", 256), IdempotencyKey: strings.Repeat("k", 255)},
		{Name: "a", IdempotencyKey: "!~"},
	} {
		if _, err := c.EnsureSubproject(t.Context(), req); err != nil {
			t.Errorf("邊界值應接受：%v", err)
		}
	}
}

func TestSubprojectPaging(t *testing.T) {
	t.Parallel()
	// pages 回傳前 last-1 頁空白，第 last 頁有目標。
	pages := func(g *gateway, last int) {
		g.set(opSubs, func(h *hit) {
			if h.n < last {
				h.json(200, subPage("c"+strconv.Itoa(h.n)))
				return
			}
			h.json(200, subPage("", okSub()))
		})
	}
	for _, last := range []int{3, 100} {
		g := newGateway(t)
		pages(g, last)
		got, found, err := newClient(t, childSource(g.source())).FindSubproject(t.Context())
		if err != nil || !found || got.ID != child || g.count(opSubs) != last {
			t.Fatalf("%d 頁：%+v %v %v，請求 %d", last, got, found, err, g.count(opSubs))
		}
		for i, h := range g.requests(opSubs) {
			cursor := ""
			if i > 0 {
				cursor = "c" + strconv.Itoa(i)
			}
			if h.query.Get("externalProjectId") != external || h.query.Get("cursor") != cursor {
				t.Fatalf("第 %d 頁查詢 %v", i+1, h.query)
			}
		}
	}
	g := newGateway(t)
	pages(g, 101)
	_, err := newClient(t, childSource(g.source())).EnsureSubproject(t.Context(), ensureReq)
	want(t, err, rudy.InvalidResponse)
	if g.count(opSubs) != 100 || g.count(opCreate) != 0 {
		t.Errorf("超過 100 頁：查找 %d、建立 %d", g.count(opSubs), g.count(opCreate))
	}

	g = newGateway(t)
	g.set(opSubs, func(h *hit) {
		if h.n > 10 {
			h.problem(403, "")
			return
		}
		h.json(200, subPage("same"))
	})
	_, err = newClient(t, childSource(g.source())).EnsureSubproject(t.Context(), ensureReq)
	want(t, err, rudy.InvalidResponse)
	if g.count(opSubs) > 3 || g.count(opCreate) != 0 {
		t.Errorf("游標重複：查找 %d、建立 %d", g.count(opSubs), g.count(opCreate))
	}
}

func TestSubprojectVerification(t *testing.T) {
	t.Parallel()
	without := okSub()
	delete(without, "id")
	cases := []struct {
		name  string
		items []obj
		kind  rudy.ErrorKind
	}{
		{"母專案不符", []obj{sub(child, "project-9", external, "AVAILABLE")}, rudy.EndpointDenied},
		{"外部識別碼不符", []obj{sub(child, parent, "other", "AVAILABLE")}, rudy.InvalidResponse},
		{"缺少識別碼", []obj{without}, rudy.InvalidResponse},
		{"識別碼空白", []obj{sub("", parent, external, "AVAILABLE")}, rudy.InvalidResponse},
		{"識別碼含斜線", []obj{sub("a/b", parent, external, "AVAILABLE")}, rudy.InvalidResponse},
		{"識別碼為上層", []obj{sub("..", parent, external, "AVAILABLE")}, rudy.InvalidResponse},
		{"多個子專案", []obj{okSub(), sub("project-3", parent, external, "AVAILABLE")}, rudy.InvalidResponse},
	}
	for _, tc := range cases {
		// 問題項目放在第二頁，也須逐一核對。
		for _, paged := range []bool{false, true} {
			g := newGateway(t)
			g.set(opSubs, func(h *hit) {
				items := tc.items
				if paged {
					if h.query.Get("cursor") == "" {
						h.json(200, subPage("next", items[:len(items)-1]...))
						return
					}
					items = items[len(items)-1:]
				}
				h.json(200, subPage("", items...))
			})
			c := newClient(t, childSource(g.source()))
			_, found, err := c.FindSubproject(t.Context())
			if !errors.Is(err, tc.kind) || found {
				t.Errorf("%s（分頁=%v）Find：%v %v", tc.name, paged, found, err)
			}
			_, err = c.EnsureSubproject(t.Context(), ensureReq)
			want(t, err, tc.kind)
			_, err = c.Discover(t.Context())
			want(t, err, tc.kind)
			if g.count(opCreate) != 0 || g.count(opList) != 0 {
				t.Errorf("%s：建立 %d、目錄 %d", tc.name, g.count(opCreate), g.count(opList))
			}
		}
	}
}

func TestEnsureLookupFailureDoesNotCreate(t *testing.T) {
	t.Parallel()
	server := rudytest.NewCorgi(t)
	c := newClient(t, noRetry(childSource(server.Source())))
	server.Fail(rudytest.ListSubprojects, rudytest.Forbidden(), rudytest.Unavailable(), rudytest.Malformed())
	for _, kind := range []rudy.ErrorKind{rudy.PermissionDenied, rudy.Unavailable, rudy.InvalidResponse} {
		_, err := c.EnsureSubproject(t.Context(), ensureReq)
		want(t, err, kind)
		if unknown(err) {
			t.Errorf("查找失敗沒有建立，不應結果不明：%v", err)
		}
	}
	if server.Count(rudytest.CreateSubproject) != 0 {
		t.Error("查找失敗時不可建立")
	}
}

func TestEnsureWithRudytestFaults(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		fault rudytest.Fault
		kind  rudy.ErrorKind // 零值表示查回成功。
	}{
		{"回應遺失", rudytest.LoseResponse(), 0},
		{"處理前中斷", rudytest.Disconnect(), rudy.Unavailable},
		{"格式錯誤", rudytest.Malformed(), rudy.InvalidResponse},
		{"503", rudytest.Unavailable(), rudy.Unavailable},
	}
	for _, tc := range cases {
		server := rudytest.NewCorgi(t)
		c := newClient(t, childSource(server.Source()))
		server.Fail(rudytest.CreateSubproject, tc.fault)
		got, err := c.EnsureSubproject(t.Context(), ensureReq)
		if tc.kind == 0 {
			if err != nil || got.ID != child {
				t.Errorf("%s：%+v %v", tc.name, got, err)
			}
		} else if !errors.Is(err, tc.kind) || !unknown(err) {
			t.Errorf("%s：%v，應為 %v 且結果不明", tc.name, err, tc.kind)
		}
		if server.Count(rudytest.CreateSubproject) != 1 || server.Count(rudytest.ListSubprojects) != 2 {
			t.Errorf("%s：建立 %d、查找 %d", tc.name, server.Count(rudytest.CreateSubproject), server.Count(rudytest.ListSubprojects))
		}
		// 以相同請求再呼叫，不重複建案。
		if _, err := c.EnsureSubproject(t.Context(), ensureReq); err != nil || len(server.Subprojects()) != 1 {
			t.Errorf("%s 再呼叫：%v，子專案 %d", tc.name, err, len(server.Subprojects()))
		}
	}
}

func TestEnsureCreateResponses(t *testing.T) {
	t.Parallel()
	type result int
	const (
		undetermined result = iota // 再查一次，查無為結果不明。
		conflict                   // 再查一次，查無不附結果不明。
		rejected                   // 不再查找。
		redirected                 // 不再查找，結果不明。
	)
	status := func(code int) func(*hit) { return func(h *hit) { h.problem(code, "") } }
	reply := func(code int, v obj) func(*hit) { return func(h *hit) { h.json(code, v) } }
	cases := []struct {
		name   string
		create func(*hit)
		result result
		kind   rudy.ErrorKind // 零值不核對。
	}{
		{"408", status(408), undetermined, 0},
		{"500", status(500), undetermined, rudy.Unavailable},
		{"502", status(502), undetermined, rudy.Unavailable},
		{"503", status(503), undetermined, rudy.Unavailable},
		{"504", status(504), undetermined, 0},
		{"201 母專案不符", reply(201, sub(child, "project-9", external, "AVAILABLE")), undetermined, rudy.EndpointDenied},
		{"201 外部識別碼不符", reply(201, sub(child, parent, "other", "AVAILABLE")), undetermined, rudy.InvalidResponse},
		{"201 缺少內容", reply(201, obj{}), undetermined, 0},
		{"200 無法解析", func(h *hit) { h.send(200, "{") }, undetermined, rudy.InvalidResponse},
		{"本文中斷", func(h *hit) {
			h.w.Header().Set("Content-Length", "500")
			h.send(201, `{"id":`)
			h.w.(http.Flusher).Flush()
			h.drop()
		}, undetermined, 0},
		{"409", status(409), conflict, rudy.InvalidRequest},
		{"400", status(400), rejected, rudy.InvalidRequest},
		{"401", status(401), rejected, rudy.AuthenticationFailed},
		{"403", status(403), rejected, rudy.PermissionDenied},
		{"404", status(404), rejected, rudy.InvalidRequest},
		{"422", status(422), rejected, 0},
		{"429", status(429), rejected, rudy.RateLimited},
		{"501", status(501), rejected, 0},
		{"307", func(h *hit) {
			h.w.Header().Set("Location", basePath+"/v1/projects/project-1/elsewhere")
			h.w.WriteHeader(307)
		}, redirected, rudy.EndpointDenied},
	}
	for _, tc := range cases {
		for _, appears := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/查到=%v", tc.name, appears), func(t *testing.T) {
				t.Parallel()
				g := newGateway(t)
				if appears {
					g.appears(okSub())
				}
				g.set(opCreate, tc.create)
				got, err := newClient(t, noRetry(childSource(g.source()))).EnsureSubproject(t.Context(), ensureReq)
				relook := tc.result == undetermined || tc.result == conflict
				lookups := 1
				if relook {
					lookups = 2
				}
				if g.count(opCreate) != 1 || g.count(opSubs) != lookups || len(g.requests()) != 1+lookups {
					t.Errorf("建立 %d、查找 %d（應 %d）、總計 %d", g.count(opCreate), g.count(opSubs), lookups, len(g.requests()))
				}
				if relook && appears {
					if err != nil || got.ID != child {
						t.Errorf("查到應視為成功：%+v %v", got, err)
					}
					return
				}
				if err == nil {
					t.Fatal("應回錯誤")
				}
				if tc.kind != 0 {
					want(t, err, tc.kind)
				}
				if wantUnknown := tc.result == undetermined || tc.result == redirected; unknown(err) != wantUnknown {
					t.Errorf("UnknownOutcome = %v，應為 %v（%v）", unknown(err), wantUnknown, err)
				}
				if tc.result == conflict && details(t, err).HTTPStatus != 409 {
					t.Errorf("409 應保留狀態碼：%+v", details(t, err))
				}
			})
		}
	}
}

func TestEnsureRelookupFails(t *testing.T) {
	t.Parallel()
	for status, kind := range map[int]rudy.ErrorKind{503: rudy.Unavailable, 409: rudy.InvalidRequest} {
		g := newGateway(t)
		g.set(opSubs, func(h *hit) {
			if h.n == 1 {
				h.json(200, subPage(""))
				return
			}
			h.problem(403, "")
		})
		g.set(opCreate, func(h *hit) { h.problem(status, "") })
		_, err := newClient(t, childSource(g.source())).EnsureSubproject(t.Context(), ensureReq)
		want(t, err, kind)
		if unknown(err) != (status == 503) || g.count(opCreate) != 1 || g.count(opSubs) != 2 {
			t.Errorf("%d 查回失敗：%v，建立 %d、查找 %d", status, err, g.count(opCreate), g.count(opSubs))
		}
	}
}

func TestEnsureSuccessBodies(t *testing.T) {
	t.Parallel()
	for _, status := range []int{200, 201} {
		for _, state := range []string{"AVAILABLE", "ARCHIVED", "SUSPENDED"} {
			g := newGateway(t)
			g.set(opCreate, func(h *hit) { h.json(status, sub(child, parent, external, state)) })
			got, err := newClient(t, childSource(g.source())).EnsureSubproject(t.Context(), ensureReq)
			if got.ID != child || got.Status != state || g.count(opSubs) != 1 {
				t.Errorf("%d %s：%+v，查找 %d", status, state, got, g.count(opSubs))
			}
			if state == "ARCHIVED" {
				wantCode(t, err, rudy.InvalidRequest, corgi.CodeSubprojectArchived)
			} else if err != nil {
				t.Errorf("%d %s：%v", status, state, err)
			}
		}
	}
}

// 連線前失敗為未送出：查找回覆前關閉監聽，建立請求便連不上。
func TestEnsureNotSent(t *testing.T) {
	t.Parallel()
	g := newGateway(t)
	g.set(opSubs, func(h *hit) {
		g.srv.Listener.Close()
		h.json(200, subPage(""))
	})
	_, err := newClient(t, childSource(g.source())).EnsureSubproject(t.Context(), ensureReq)
	want(t, err, rudy.Unavailable)
	if unknown(err) || g.count(opSubs) != 1 {
		t.Errorf("未送出不附 UnknownOutcome、不再查找：%v，查找 %d", err, g.count(opSubs))
	}
}

func TestEnsureSendTimeout(t *testing.T) {
	t.Parallel()
	g := newGateway(t)
	g.set(opCreate, func(h *hit) { <-h.r.Context().Done() })
	source := childSource(g.source())
	source.Timeouts.Send = 100 * time.Millisecond
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	_, err := newClient(t, source).EnsureSubproject(ctx, ensureReq)
	want(t, err, rudy.Timeout)
	if !unknown(err) || ctx.Err() != nil || g.count(opCreate) != 1 || g.count(opSubs) != 2 {
		t.Errorf("Send 期限：%v，建立 %d、查找 %d", err, g.count(opCreate), g.count(opSubs))
	}
}

func TestEnsureCallerStops(t *testing.T) {
	t.Parallel()
	for _, cause := range []error{context.Canceled, context.DeadlineExceeded} {
		g := newGateway(t)
		ctx, cancel := context.WithCancel(t.Context())
		if cause == context.DeadlineExceeded {
			ctx, cancel = context.WithTimeout(t.Context(), 500*time.Millisecond)
		}
		g.set(opCreate, func(h *hit) {
			if cause == context.Canceled {
				cancel()
			}
			<-h.r.Context().Done()
		})
		rec := &recorder{}
		source := childSource(g.source())
		source.Runtime.Observer = rec
		_, err := newClient(t, source).EnsureSubproject(ctx, ensureReq)
		cancel()
		if !errors.Is(err, cause) || !unknown(err) || g.count(opCreate) != 1 || g.count(opSubs) != 1 {
			t.Errorf("%v：%v，建立 %d、查找 %d", cause, err, g.count(opCreate), g.count(opSubs))
		}
		if len(rec.got) != 1 || !rec.got[0].Failed || !rec.got[0].OutcomeUnknown || rec.ctx[0] != nil {
			t.Errorf("%v 觀測：%+v %v", cause, rec.got, rec.ctx)
		}
	}
}

func TestEnsureConcurrent(t *testing.T) {
	t.Parallel()
	for _, sameKey := range []bool{true, false} {
		server := rudytest.NewCorgi(t)
		c := newClient(t, childSource(server.Source()))
		var wg sync.WaitGroup
		const n = 8
		ids, errs := make([]string, n), make([]error, n)
		for i := range n {
			wg.Add(1)
			go func() {
				defer wg.Done()
				req := ensureReq
				if !sameKey {
					req.IdempotencyKey = "intent-" + strconv.Itoa(i)
				}
				var got corgi.Subproject
				got, errs[i] = c.EnsureSubproject(t.Context(), req)
				ids[i] = got.ID
			}()
		}
		wg.Wait()
		for i := range n {
			if errs[i] != nil || ids[i] != child {
				t.Errorf("同鍵=%v 第 %d 個：%q %v", sameKey, i, ids[i], errs[i])
			}
		}
		if len(server.Subprojects()) != 1 || server.Count(rudytest.CreateSubproject) > n {
			t.Errorf("同鍵=%v：子專案 %d、建立 %d", sameKey, len(server.Subprojects()), server.Count(rudytest.CreateSubproject))
		}
	}
}
