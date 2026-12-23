// RU-12：Stream 的事件、成果彙整、停止與中斷條件、期限及回呼（A10、A12）。
package agent_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kywk/rudy"
)

// ---- 事件串流伺服器 ----

type sse struct {
	c     *call
	flush func()
}

// stream 送出成功標頭。
func (c *call) stream() *sse {
	c.w.Header().Set("Content-Type", "text/event-stream")
	c.w.WriteHeader(200)
	s := &sse{c: c, flush: c.w.(http.Flusher).Flush}
	s.flush()
	return s
}

// envelope 依繫結包裝事件物件，payload 原樣嵌入。
func (s *sse) envelope(payload string) string {
	if s.c.rpc {
		return `{"jsonrpc":"2.0","id":` + string(s.c.rpcID) + `,"result":` + payload + `}`
	}
	return payload
}

func (s *sse) write(raw string) {
	io.WriteString(s.c.w, raw)
	s.flush()
}

func (s *sse) send(payloads ...string) {
	var b strings.Builder
	for _, p := range payloads {
		// 事件內的換行拆成多行 data，接收端接回後與原文相同。
		b.WriteString("data: " + strings.ReplaceAll(s.envelope(p), "\n", "\ndata: ") + "\n\n")
	}
	s.write(b.String())
}

// abort 不寫結尾區塊就斷線。
func abort() { panic(http.ErrAbortHandler) }

// emit 送出事件後正常結束串流。
func emit(payloads ...string) handler {
	return func(c *call) { c.stream().send(payloads...) }
}

// emitHang 送出事件後不關閉連線。
func emitHang(payloads ...string) handler {
	return func(c *call) {
		c.stream().send(payloads...)
		c.hang()
	}
}

// ---- 事件內容 ----

func taskEvent(state string) string { return `{"task":` + taskJSON(taskID, state) + `}` }

func statusEvent(state, message string) string {
	return `{"statusUpdate":{"taskId":"` + taskID + `","contextId":"ctx-synthetic","status":` + statusJSON(state, message) + `}}`
}

func artifactEvent(id string, appendParts bool, parts ...string) string {
	s := `{"artifactUpdate":{"taskId":"` + taskID + `","contextId":"ctx-synthetic","artifact":{"artifactId":"` + id +
		`","parts":[` + strings.Join(parts, ",") + `]}`
	if appendParts {
		s += `,"append":true`
	}
	return s + `}}`
}

func textPart(text string) string { return `{"text":"` + text + `"}` }

func artifact(id string, parts ...string) string {
	return `{"artifactId":"` + id + `","parts":[` + strings.Join(parts, ",") + `]}`
}

const messageEvent = `{"message": {"messageId":"reply-1","role":"ROLE_AGENT","parts": ` + rawParts + ` }}`

// ---- 用戶端 ----

type recorder struct {
	mu      sync.Mutex
	log     []string
	events  []rudy.Event
	tasks   []rudy.TaskRecord
	onTask  func() error
	onEvent func(n int) error // n 為第幾個事件，從 1 起算。
}

func (r *recorder) task(_ context.Context, record rudy.TaskRecord) error {
	r.mu.Lock()
	r.log = append(r.log, "task")
	r.tasks = append(r.tasks, record)
	r.mu.Unlock()
	if r.onTask != nil {
		return r.onTask()
	}
	return nil
}

func (r *recorder) event(_ context.Context, e rudy.Event) error {
	r.mu.Lock()
	e.Raw = slices.Clone(e.Raw)
	r.log = append(r.log, "event")
	r.events = append(r.events, e)
	n := len(r.events)
	r.mu.Unlock()
	if r.onEvent != nil {
		return r.onEvent(n)
	}
	return nil
}

func (r *recorder) options() rudy.RunOptions {
	return rudy.RunOptions{OnTask: r.task, OnEvent: r.event}
}

// newStreamFake 的名片宣告串流。
func newStreamFake(t *testing.T, b binding, h handler) *fake {
	t.Helper()
	f := newFake(t, b)
	f.editCard(func(doc map[string]any) { doc["capabilities"] = map[string]any{"streaming": true} })
	f.on(h)
	return f
}

type streamRun struct {
	f      *fake
	source rudy.Source
	rec    *recorder
	res    rudy.Result
	err    error
}

// runStream 以 h 回覆串流送件。任何情況都至多開啟一次，且不發出其他操作。
func runStream(t *testing.T, b binding, h handler, edit func(*rudy.Source), rec *recorder) streamRun {
	t.Helper()
	f := newStreamFake(t, b, h)
	source := f.source()
	if edit != nil {
		edit(&source)
	}
	if rec == nil {
		rec = &recorder{}
	}
	start := time.Now()
	res, err := newClient(t, source).Stream(testContext(t), newRequest(), rec.options())
	// 測試本身的期限到期也會回 Timeout，須另外確認是來源期限生效。
	assertPrompt(t, start)
	f.assertStreamCounts(t, 1, 1, 0)
	return streamRun{f, source, rec, res, err}
}

func (r streamRun) record(status rudy.Status) rudy.TaskRecord {
	return wantRecord(r.source, newRequest(), taskID, "", r.f.b.protocol, status)
}

func assertPrompt(t *testing.T, start time.Time) {
	t.Helper()
	if d := time.Since(start); d > 8*time.Second {
		t.Errorf("耗時 %v，未在期限內返回", d)
	}
}

type wantEvent struct {
	kind     rudy.EventKind
	protocol string
	status   rudy.Status // 僅核對 task_status 事件。
	delta    string
	raw      string
}

func assertEvents(t *testing.T, got []rudy.Event, requestID, id string, want ...wantEvent) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("事件 %d 個，預期 %d 個", len(got), len(want))
	}
	for i, w := range want {
		e := got[i]
		if e.Kind != w.kind || w.protocol != "" && e.ProtocolEvent != w.protocol {
			t.Errorf("事件 %d：kind=%q protocolEvent=%q，預期 %q／%q", i, e.Kind, e.ProtocolEvent, w.kind, w.protocol)
		}
		if w.kind == rudy.EventTaskStatus && e.Status != w.status {
			t.Errorf("事件 %d：Status=%q，預期 %q", i, e.Status, w.status)
		}
		if e.TextDelta != w.delta {
			t.Errorf("事件 %d：TextDelta=%q，預期 %q", i, e.TextDelta, w.delta)
		}
		if string(e.Raw) != w.raw {
			t.Errorf("事件 %d：Raw=%q\n預期 %q", i, e.Raw, w.raw)
		}
		if e.RequestID != requestID || e.TaskID != id {
			t.Errorf("事件 %d：RequestID=%q TaskID=%q", i, e.RequestID, e.TaskID)
		}
	}
}

// assertArtifacts 核對彙整後的 artifacts：順序依首次出現，片段保留原始位元組。
func assertArtifacts(t *testing.T, raw []byte, want ...[]string) {
	t.Helper()
	if len(want) == 0 {
		if len(raw) != 0 {
			t.Errorf("RawOutput 應為空：%s", raw)
		}
		return
	}
	var got []struct {
		ID    string            `json:"artifactId"`
		Parts []json.RawMessage `json:"parts"`
	}
	unmarshal(t, raw, &got)
	if len(got) != len(want) {
		t.Fatalf("成果 %d 個，預期 %d 個：%s", len(got), len(want), raw)
	}
	for i, w := range want { // w[0] 為 artifactId，其後為片段原文。
		var parts []string
		for _, p := range got[i].Parts {
			parts = append(parts, string(p))
		}
		if got[i].ID != w[0] || !slices.Equal(parts, w[1:]) {
			t.Errorf("成果 %d：%s %q，預期 %q", i, got[i].ID, parts, w)
		}
	}
}

// ---- 正常串流 ----

func TestStreamEvents(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, b binding) {
		parts := []string{`{"text":"甲" , "x-extra":1.00}`, textPart("乙"), `{"data": ` + rawData + ` }`, textPart("丙")}
		payloads := []string{
			taskEvent("TASK_STATE_SUBMITTED"),
			statusEvent("TASK_STATE_WORKING", "進行中"),
			artifactEvent("a1", false, parts[0]),
			artifactEvent("a1", true, parts[1]),
			artifactEvent("a2", false, parts[2], parts[3]),
			statusEvent("TASK_STATE_COMPLETED", "完成"),
		}
		// 最後不關閉連線：到達結束狀態即須返回。
		start := time.Now()
		r := runStream(t, b, emitHang(payloads...), nil, nil)
		if d := time.Since(start); d > 5*time.Second {
			t.Errorf("結束狀態後 %v 才返回", d)
		}
		if r.err != nil {
			t.Fatalf("Stream: %v", r.err)
		}
		assertRecord(t, r.res, r.record(rudy.StatusCompleted))
		if r.res.Text != "甲乙\n丙" || string(r.res.Data) != rawData {
			t.Errorf("Text=%q Data=%q", r.res.Text, r.res.Data)
		}
		assertArtifacts(t, r.res.RawOutput, []string{"a1", parts[0], parts[1]}, []string{"a2", parts[2], parts[3]})
		assertMetadata(t, r.res, "a2a.state", `"TASK_STATE_COMPLETED"`)
		assertUnverified(t, r.res)
		assertNoStop(t, r.res.Task.Stop)

		if want := []string{"task", "event", "event", "event", "event", "event", "event"}; !slices.Equal(r.rec.log, want) {
			t.Errorf("回呼順序 %v", r.rec.log)
		}
		if len(r.rec.tasks) == 1 {
			if got, want := marshal(r.rec.tasks[0]), marshal(r.record(rudy.StatusAccepted)); string(got) != string(want) {
				t.Errorf("OnTask 紀錄 %s\n預期 %s", got, want)
			}
		}
		assertEvents(t, r.rec.events, "req-synthetic-1", taskID,
			wantEvent{rudy.EventTaskStatus, "task", rudy.StatusAccepted, "", payloads[0]},
			wantEvent{rudy.EventTaskStatus, "statusUpdate", rudy.StatusAccepted, "", payloads[1]},
			wantEvent{rudy.EventArtifact, "artifactUpdate", "", "甲", payloads[2]},
			wantEvent{rudy.EventArtifact, "artifactUpdate", "", "乙", payloads[3]},
			wantEvent{rudy.EventArtifact, "artifactUpdate", "", "丙", payloads[4]},
			wantEvent{rudy.EventTaskStatus, "statusUpdate", rudy.StatusCompleted, "", payloads[5]},
		)
	})
}

// 串流送件與一般送件使用相同的輸入、租戶與標頭。
func TestStreamRequest(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, b binding) {
		for _, tenant := range []string{"", "synthetic-tenant"} {
			f := newStreamFake(t, b, emit(taskEvent("TASK_STATE_COMPLETED")))
			f.editCard(func(doc map[string]any) {
				doc["capabilities"] = map[string]any{"streaming": true}
				doc["supportedInterfaces"] = []any{tenantIface(f.endpoint(), b.card, tenant)}
			})
			source := f.source()
			req := newRequest()
			req.Input = rudy.Input{JSON: json.RawMessage(`{"z":1.00,"a":9007199254740993}`)}
			req.Metadata = map[string]json.RawMessage{"vendor.z": json.RawMessage(`1.00`)}
			req.Attachments = []rudy.Attachment{{Name: "a.txt", MediaType: "text/plain", Data: []byte("x")}}
			res, err := newClient(t, source).Stream(testContext(t), req, rudy.RunOptions{})
			if err != nil {
				t.Fatalf("Stream: %v", err)
			}
			assertRecord(t, res, wantRecord(source, req, taskID, tenant, b.protocol, rudy.StatusCompleted))
			f.assertStreamCounts(t, 1, 1, 0)
			sent := f.last(t, opStream)
			checkHeaders(t, sent)
			var wire wireSend
			unmarshal(t, sent.params, &wire)
			checkParts(t, wire.Message.Parts, req)
			if wire.Message.MessageID != req.MessageID || wire.Message.Role != "ROLE_USER" || string(wire.Message.Metadata["vendor.z"]) != `1.00` {
				t.Errorf("message %s", marshal(wire.Message))
			}
			if sent.tenant != tenant || sent.method != "POST" {
				t.Errorf("method=%s tenant=%q", sent.method, sent.tenant)
			}
			if !sent.rpc {
				want := basePath + "/message:stream"
				if tenant != "" {
					want = basePath + "/" + tenant + "/message:stream"
				}
				if sent.path != want {
					t.Errorf("path = %s，預期 %s", sent.path, want)
				}
			}
		}
	})
}

func TestStreamNilCallbacks(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, b binding) {
		var rec recorder
		for _, opts := range []rudy.RunOptions{{}, {OnTask: rec.task}, {OnEvent: rec.event}} {
			f := newStreamFake(t, b, emit(taskEvent("TASK_STATE_WORKING"), artifactEvent("a1", false, textPart("甲")), statusEvent("TASK_STATE_COMPLETED", "")))
			res, err := newClient(t, f.source()).Stream(testContext(t), newRequest(), opts)
			if err != nil || res.Status != rudy.StatusCompleted || res.Text != "甲" {
				t.Errorf("status=%q text=%q err=%v", res.Status, res.Text, err)
			}
		}
		if len(rec.tasks) != 1 || len(rec.events) != 3 {
			t.Errorf("OnTask %d 次、OnEvent %d 次", len(rec.tasks), len(rec.events))
		}
	})
}

// ---- 成果彙整 ----

func TestStreamAggregation(t *testing.T) {
	t.Parallel()
	task := func(state string, artifacts ...string) string {
		return `{"task":` + fullTask(state, "", "["+strings.Join(artifacts, ",")+"]", "") + `}`
	}
	done := statusEvent("TASK_STATE_COMPLETED", "")
	old, two, fresh, three := textPart("舊"), textPart("二"), textPart("新"), textPart("三")
	first, second := `{"data": {"a":1.00,  "b":9007199254740993}}`, `{"data":{"a":2}}`
	cases := []struct {
		name     string
		payloads []string
		text     string
		data     string
		output   [][]string
	}{
		{"取代同一成果並保持順序", []string{artifactEvent("a1", false, old), artifactEvent("a2", false, two), artifactEvent("a1", false, fresh), done},
			"新\n二", "", [][]string{{"a1", fresh}, {"a2", two}}},
		{"交錯接續", []string{artifactEvent("a1", false, old), artifactEvent("a2", false, two), artifactEvent("a1", true, fresh), artifactEvent("a2", true, three), done},
			"舊新\n二三", "", [][]string{{"a1", old, fresh}, {"a2", two, three}}},
		{"接續尚未出現的成果", []string{artifactEvent("a1", true, old), done}, "舊", "", [][]string{{"a1", old}}},
		{"任務事件的成果取代彙整內容", []string{artifactEvent("a1", false, old), artifactEvent("a2", false, two), task("TASK_STATE_WORKING", artifact("b1", fresh)), done},
			"新", "", [][]string{{"b1", fresh}}},
		{"任務事件不帶成果時保留", []string{artifactEvent("a1", false, old), taskEvent("TASK_STATE_WORKING"), done}, "舊", "", [][]string{{"a1", old}}},
		{"接續任務事件的成果", []string{task("TASK_STATE_WORKING", artifact("a1", old)), artifactEvent("a1", true, fresh), done},
			"舊新", "", [][]string{{"a1", old, fresh}}},
		{"最後的任務事件帶成果", []string{artifactEvent("a1", false, old), task("TASK_STATE_COMPLETED", artifact("a1", fresh, first))},
			"新", `{"a":1.00,  "b":9007199254740993}`, [][]string{{"a1", fresh, first}}},
		{"兩個 data", []string{artifactEvent("a1", false, first), artifactEvent("a2", false, second), done}, "", "", [][]string{{"a1", first}, {"a2", second}}},
		{"取代後只剩一個 data", []string{artifactEvent("a1", false, first), artifactEvent("a1", false, second), done}, "", `{"a":2}`, [][]string{{"a1", second}}},
		{"沒有成果採狀態訊息", []string{taskEvent("TASK_STATE_WORKING"), statusEvent("TASK_STATE_COMPLETED", "狀態訊息")}, "狀態訊息", "", nil},
		{"什麼都沒有", []string{taskEvent("TASK_STATE_WORKING"), done}, "", "", nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			each(t, func(t *testing.T, b binding) {
				r := runStream(t, b, emit(c.payloads...), nil, nil)
				if r.err != nil {
					t.Fatalf("Stream: %v", r.err)
				}
				assertStatus(t, r.res.Status, rudy.StatusCompleted)
				// 沒有文字的成果是否留下分隔行未定義，只核對有內容的部分。
				if got := strings.Trim(r.res.Text, "\n"); got != c.text {
					t.Errorf("Text = %q，預期 %q", r.res.Text, c.text)
				}
				if string(r.res.Data) != c.data {
					t.Errorf("Data = %q，預期 %q", r.res.Data, c.data)
				}
				assertArtifacts(t, r.res.RawOutput, c.output...)
				if n := len(r.rec.events); n != len(c.payloads) {
					t.Errorf("事件 %d 個，預期 %d", n, len(c.payloads))
				}
			})
		})
	}
}

// ---- 停止條件 ----

func TestStreamTerminalStates(t *testing.T) {
	t.Parallel()
	for _, s := range states {
		if s.status == rudy.StatusAccepted {
			continue
		}
		t.Run(s.state, func(t *testing.T) {
			t.Parallel()
			each(t, func(t *testing.T, b binding) {
				for name, final := range map[string]string{"statusUpdate": statusEvent(s.state, ""), "task": taskEvent(s.state)} {
					// 結束狀態之後的事件不再交付。
					r := runStream(t, b, emitHang(taskEvent("TASK_STATE_WORKING"), final, artifactEvent("late", false, textPart("晚"))), nil, nil)
					if r.err != nil {
						t.Fatalf("%s: %v", name, r.err)
					}
					assertRecord(t, r.res, r.record(s.status))
					assertMetadata(t, r.res, "a2a.state", `"`+s.state+`"`)
					assertOutput(t, r.res, "", "", "")
					if len(r.rec.events) != 2 || r.rec.events[1].Status != s.status {
						t.Errorf("%s：事件 %d 個", name, len(r.rec.events))
					}
				}
			})
		})
	}
}

func TestStreamNeedsInput(t *testing.T) {
	t.Parallel()
	for _, state := range []string{"TASK_STATE_INPUT_REQUIRED", "TASK_STATE_AUTH_REQUIRED"} {
		t.Run(state, func(t *testing.T) {
			t.Parallel()
			each(t, func(t *testing.T, b binding) {
				r := runStream(t, b, emitHang(taskEvent("TASK_STATE_WORKING"), statusEvent(state, secretReply)), nil, nil)
				assertKinds(t, r.err, rudy.UnsupportedCapability)
				assertNoLeak(t, r.err)
				if got := sourceError(t, r.err).SourceCode; got != state {
					t.Errorf("SourceCode = %q", got)
				}
				assertRecord(t, r.res, r.record(rudy.StatusAccepted))
				assertMetadata(t, r.res, "a2a.state", `"`+state+`"`)
				if r.res.Text != secretReply || len(r.rec.events) != 2 {
					t.Errorf("Text=%q 事件 %d 個", r.res.Text, len(r.rec.events))
				}
			})
		})
	}
}

func TestStreamImmediateMessage(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, b binding) {
		r := runStream(t, b, emitHang(messageEvent), nil, nil)
		if r.err != nil {
			t.Fatalf("Stream: %v", r.err)
		}
		assertStatus(t, r.res.Status, rudy.StatusCompleted)
		if r.res.Task != nil || r.res.TaskID != "" || len(r.rec.tasks) != 0 {
			t.Errorf("立即訊息不得附任務：%q %d", r.res.TaskID, len(r.rec.tasks))
		}
		assertOutput(t, r.res, "甲乙", rawData, rawParts)
		assertUnverified(t, r.res)
		if len(r.rec.events) > 0 {
			r.rec.events[0].TextDelta = "" // 立即訊息事件是否帶 TextDelta 未定義。
		}
		assertEvents(t, r.rec.events, "req-synthetic-1", "",
			wantEvent{rudy.EventProtocol, "message", "", "", messageEvent})
	})
}

// 首個事件不是任務快照時，仍在該事件之前呼叫 OnTask。
func TestStreamTaskIDFromUpdate(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, b binding) {
		for name, first := range map[string]string{
			"statusUpdate":   statusEvent("TASK_STATE_WORKING", ""),
			"artifactUpdate": artifactEvent("a1", false, textPart("甲")),
		} {
			r := runStream(t, b, emit(first, statusEvent("TASK_STATE_COMPLETED", "")), nil, nil)
			if r.err != nil {
				t.Fatalf("%s: %v", name, r.err)
			}
			assertRecord(t, r.res, r.record(rudy.StatusCompleted))
			if want := []string{"task", "event", "event"}; !slices.Equal(r.rec.log, want) {
				t.Errorf("%s 回呼順序 %v", name, r.rec.log)
			} else if got := r.rec.tasks[0]; got.TaskID != taskID || got.Status != rudy.StatusAccepted || got.MessageID != "msg-synthetic-1" {
				t.Errorf("%s OnTask 紀錄 %s", name, marshal(got))
			}
		}
	})
}

// 未知事件原樣交付後繼續。
func TestStreamUnknownEvent(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, b binding) {
		before := `{"syntheticPing": {"n":1.00} }`
		after := `{"syntheticProgress":{"big":9007199254740993}}`
		r := runStream(t, b, emit(before, taskEvent("TASK_STATE_WORKING"), after, statusEvent("TASK_STATE_COMPLETED", "")), nil, nil)
		if r.err != nil {
			t.Fatalf("Stream: %v", r.err)
		}
		assertRecord(t, r.res, r.record(rudy.StatusCompleted))
		if want := []string{"event", "task", "event", "event", "event"}; !slices.Equal(r.rec.log, want) {
			t.Fatalf("回呼順序 %v", r.rec.log)
		}
		for i, c := range map[int]struct{ raw, id string }{0: {before, ""}, 2: {after, taskID}} {
			e := r.rec.events[i]
			if e.Kind != rudy.EventProtocol || string(e.Raw) != c.raw || e.TaskID != c.id || e.RequestID != "req-synthetic-1" {
				t.Errorf("事件 %d：kind=%q taskID=%q raw=%s", i, e.Kind, e.TaskID, e.Raw)
			}
		}
	})
}

// ---- SSE 格式 ----

func TestStreamSSEFormats(t *testing.T) {
	t.Parallel()
	working := taskEvent("TASK_STATE_WORKING")
	done := statusEvent("TASK_STATE_COMPLETED", "")
	cases := map[string]func(s *sse){
		"資料前沒有空白": func(s *sse) { s.write("data:" + s.envelope(working) + "\n\ndata:" + s.envelope(done) + "\n\n") },
		"CRLF": func(s *sse) {
			s.write("data: " + s.envelope(working) + "\r\n\r\ndata: " + s.envelope(done) + "\r\n\r\n")
		},
		"註解與其他欄位": func(s *sse) {
			s.write(": ping\n\nretry: 10\nevent: synthetic\nid: 1\ndata: " + s.envelope(working) + "\n\n\n\n: ping\ndata: " + s.envelope(done) + "\nid: 2\n\n")
		},
		"逐位元組送達": func(s *sse) {
			for _, c := range []byte("data: " + s.envelope(working) + "\n\ndata: " + s.envelope(done) + "\n\n") {
				s.write(string([]byte{c}))
			}
		},
	}
	for name, write := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			each(t, func(t *testing.T, b binding) {
				r := runStream(t, b, func(c *call) { write(c.stream()) }, nil, nil)
				if r.err != nil {
					t.Fatalf("Stream: %v", r.err)
				}
				assertEvents(t, r.rec.events, "req-synthetic-1", taskID,
					wantEvent{rudy.EventTaskStatus, "task", rudy.StatusAccepted, "", working},
					wantEvent{rudy.EventTaskStatus, "statusUpdate", rudy.StatusCompleted, "", done})
			})
		})
	}
}

// 多行 data 以換行接回，原始位元組不重新編碼。
func TestStreamMultilineData(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, b binding) {
		head, tail := `{"statusUpdate":{"taskId":"`+taskID+`",`, `"contextId":"c","status":{"state":"TASK_STATE_COMPLETED"}}}`
		r := runStream(t, b, func(c *call) {
			s := c.stream()
			whole := s.envelope(head + "\x00" + tail)
			s.write("data: " + strings.Replace(whole, "\x00", "\ndata: ", 1) + "\n\n")
		}, nil, nil)
		if r.err != nil {
			t.Fatalf("Stream: %v", r.err)
		}
		assertStatus(t, r.res.Status, rudy.StatusCompleted)
		if len(r.rec.events) != 1 || string(r.rec.events[0].Raw) != head+"\n"+tail {
			t.Errorf("事件 %d 個", len(r.rec.events))
		}
	})
}

func TestStreamLargeEvent(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, b binding) {
		large := strings.Repeat("甲", 400_000) // 約 1.2 MB，超過 bufio.Scanner 預設上限。
		r := runStream(t, b, emit(artifactEvent("a1", false, textPart(large)), statusEvent("TASK_STATE_COMPLETED", "")), nil, nil)
		if r.err != nil {
			t.Fatalf("Stream: %v", r.err)
		}
		if r.res.Text != large {
			t.Errorf("Text 長度 %d", len(r.res.Text))
		}
	})
}

// ---- 送件前條件 ----

func TestStreamPreconditions(t *testing.T) {
	t.Parallel()
	streaming := func(v any) func(map[string]any) {
		return func(doc map[string]any) { doc["capabilities"] = v }
	}
	cases := []struct {
		name     string
		card     func(map[string]any)
		request  func(*rudy.Request)
		deadline time.Time
		kind     rudy.ErrorKind
	}{
		{name: "名片宣告不支援串流", card: streaming(map[string]any{"streaming": false}), kind: rudy.UnsupportedCapability},
		{name: "名片未宣告能力", card: streaming(map[string]any{}), kind: rudy.UnsupportedCapability},
		{name: "必要擴充", card: streaming(map[string]any{"streaming": true, "extensions": []any{map[string]any{"uri": "https://example.invalid/e", "required": true}}}), kind: rudy.UnsupportedCapability},
		{name: "附件類型不支援", request: func(r *rudy.Request) {
			r.Attachments = []rudy.Attachment{{Name: "a.png", MediaType: "image/png", Data: []byte("x")}}
		}, kind: rudy.UnsupportedCapability},
		{name: "指定遠端期限", deadline: time.Now().Add(time.Hour), kind: rudy.UnsupportedCapability},
		{name: "遠端期限已過", deadline: time.Now().Add(-time.Hour), kind: rudy.UnsupportedCapability},
		{name: "缺 MessageID", request: func(r *rudy.Request) { r.MessageID = "" }, kind: rudy.InvalidRequest},
		{name: "輸入皆無", request: func(r *rudy.Request) { r.Input = rudy.Input{} }, kind: rudy.InvalidRequest},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			each(t, func(t *testing.T, b binding) {
				f := newStreamFake(t, b, emit(taskEvent("TASK_STATE_COMPLETED")))
				if c.card != nil {
					f.editCard(c.card)
				}
				req := newRequest()
				if c.request != nil {
					c.request(&req)
				}
				var rec recorder
				opts := rec.options()
				opts.RemoteDeadline = c.deadline
				res, err := newClient(t, f.source()).Stream(testContext(t), req, opts)
				assertNotSent(t, res, err, c.kind)
				if len(rec.log) != 0 {
					t.Errorf("未送件卻呼叫回呼 %v", rec.log)
				}
				if n := len(f.ops(opStream, opSend, opGet, opCancel, opSubscribe, opOther)); n != 0 {
					t.Errorf("出現 %d 個非名片請求", n)
				}
				if c.kind == rudy.InvalidRequest {
					f.assertNoConnections(t)
				}
			})
		})
	}
}

// Stream 一律需要名片，之後沿用。
func TestStreamCard(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, b binding) {
		f := newStreamFake(t, b, emit(taskEvent("TASK_STATE_COMPLETED")))
		client := newClient(t, f.source())
		for range 2 {
			if _, err := client.Stream(testContext(t), newRequest(), rudy.RunOptions{}); err != nil {
				t.Fatalf("Stream: %v", err)
			}
		}
		f.assertStreamCounts(t, 1, 2, 0)

		broken := newStreamFake(t, b, emit(taskEvent("TASK_STATE_COMPLETED")))
		broken.onCard(status(403))
		res, err := newClient(t, broken.source()).Stream(testContext(t), newRequest(), rudy.RunOptions{})
		assertNotSent(t, res, err, rudy.PermissionDenied)
		broken.assertStreamCounts(t, 1, 0, 0)
	})
}

func TestStreamNotSent(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, b binding) {
		f := newStreamFake(t, b, emit(taskEvent("TASK_STATE_COMPLETED")))
		source := f.source()
		client := newClient(t, source)
		if _, err := client.Discover(testContext(t)); err != nil {
			t.Fatalf("Discover: %v", err)
		}
		cancelled, cancel := context.WithCancel(testContext(t))
		cancel()
		res, err := client.Stream(cancelled, newRequest(), rudy.RunOptions{})
		assertNotSent(t, res, err)
		if !errors.Is(err, context.Canceled) {
			t.Errorf("err = %v", err)
		}
		creds(source).revoke(credRef)
		res, err = client.Stream(testContext(t), newRequest(), rudy.RunOptions{})
		assertNotSent(t, res, err, rudy.AuthenticationFailed)
		creds(source).mu.Lock()
		delete(creds(source).fail, credRef)
		creds(source).mu.Unlock()
		f.server.Close()
		res, err = client.Stream(testContext(t), newRequest(), rudy.RunOptions{})
		assertNotSent(t, res, err, rudy.Unavailable)
		f.assertStreamCounts(t, 1, 0, 0)
	})
}

// ---- 開啟串流的錯誤 ----

// failStream 核對尚未取得任務識別碼時的失敗：拒絕或不明，附紀錄且不呼叫回呼。
func failStream(t *testing.T, b binding, h handler, edit func(*rudy.Source), status rudy.Status, kinds ...rudy.ErrorKind) streamRun {
	t.Helper()
	r := runStream(t, b, h, edit, nil)
	if status == rudy.StatusUnknown {
		kinds = append(kinds, rudy.UnknownOutcome)
	}
	assertKinds(t, r.err, kinds...)
	assertNoLeak(t, r.err)
	assertRecord(t, r.res, wantRecord(r.source, newRequest(), "", "", b.protocol, status))
	assertOutput(t, r.res, "", "", "")
	if len(r.rec.log) != 0 {
		t.Errorf("不得呼叫回呼：%v", r.rec.log)
	}
	return r
}

func TestStreamOpenHTTPStatus(t *testing.T) {
	t.Parallel()
	cases := []struct {
		code   int
		status rudy.Status
		kind   rudy.ErrorKind
	}{
		{400, rudy.StatusRejected, rudy.InvalidRequest},
		{401, rudy.StatusRejected, rudy.AuthenticationFailed},
		{403, rudy.StatusRejected, rudy.PermissionDenied},
		{429, rudy.StatusRejected, rudy.RateLimited},
		{501, rudy.StatusRejected, rudy.UnsupportedCapability},
		{408, rudy.StatusUnknown, rudy.Timeout},
		{500, rudy.StatusUnknown, rudy.Unavailable},
		{503, rudy.StatusUnknown, rudy.Unavailable},
	}
	for _, c := range cases {
		t.Run(http.StatusText(c.code), func(t *testing.T) {
			t.Parallel()
			each(t, func(t *testing.T, b binding) {
				r := failStream(t, b, func(call *call) {
					call.w.Header().Set("Retry-After", "7")
					call.plain(c.code)
				}, nil, c.status, c.kind)
				d := sourceError(t, r.err)
				if d.HTTPStatus != c.code || d.RetryAfter == nil || *d.RetryAfter != 7*time.Second {
					t.Errorf("HTTPStatus=%d RetryAfter=%v", d.HTTPStatus, d.RetryAfter)
				}
			})
		})
	}
}

// JSON-RPC 錯誤以 HTTP 200 的 JSON 回覆，HTTP+JSON 以錯誤狀態碼回覆。
func TestStreamOpenNamedErrors(t *testing.T) {
	t.Parallel()
	for _, e := range namedErrors {
		t.Run(e.reason, func(t *testing.T) {
			t.Parallel()
			each(t, func(t *testing.T, b binding) {
				r := failStream(t, b, func(c *call) { c.named(e) }, nil, rudy.StatusRejected, e.kind)
				if got := sourceError(t, r.err).SourceCode; got != e.reason {
					t.Errorf("SourceCode = %q", got)
				}
			})
		})
	}
}

// JSON-RPC 錯誤也可能是串流中的第一個事件。
func TestStreamFirstEventError(t *testing.T) {
	t.Parallel()
	cases := []struct {
		code   int
		reason string
		status rudy.Status
		kind   rudy.ErrorKind
	}{
		{-32602, "INVALID_PARAMS", rudy.StatusRejected, rudy.InvalidRequest},
		{-32004, "UNSUPPORTED_OPERATION", rudy.StatusRejected, rudy.UnsupportedCapability},
		{-31403, "UNAUTHORIZED", rudy.StatusRejected, rudy.PermissionDenied},
		{-32603, "INTERNAL_ERROR", rudy.StatusUnknown, rudy.Unavailable},
		{-32006, "INVALID_AGENT_RESPONSE", rudy.StatusUnknown, rudy.InvalidResponse},
	}
	for _, c := range cases {
		t.Run(c.reason, func(t *testing.T) {
			t.Parallel()
			r := failStream(t, jsonRPC, func(call *call) { call.stream().write(rpcErrorEvent(call, c.code, c.reason)) }, nil, c.status, c.kind)
			if got := sourceError(t, r.err).SourceCode; got != c.reason {
				t.Errorf("SourceCode = %q", got)
			}
		})
	}
}

func rpcErrorEvent(c *call, code int, reason string) string {
	return "data: " + string(marshal(map[string]any{"jsonrpc": "2.0", "id": c.rpcID,
		"error": map[string]any{"code": code, "message": secretEcho, "data": []any{errorInfo(reason)}}})) + "\n\n"
}

func TestStreamOpenInvalid(t *testing.T) {
	t.Parallel()
	body := func(contentType, s string) handler {
		return func(c *call) {
			c.w.Header().Set("Content-Type", contentType)
			io.WriteString(c.w, s)
		}
	}
	event := func(s string) handler { return func(c *call) { c.stream().write("data: " + s + "\n\n") } }
	cases := []struct {
		name string
		h    handler
		kind rudy.ErrorKind
	}{
		{"HTML", body("text/html", "<html>"+secretEcho), rudy.InvalidResponse},
		{"一般 JSON 回覆", func(c *call) { c.ok(taskEvent("TASK_STATE_COMPLETED")) }, rudy.InvalidResponse},
		{"標示為文字的事件", body("text/plain", "data: "+taskEvent("TASK_STATE_COMPLETED")+"\n\n"), rudy.InvalidResponse},
		{"事件不是 JSON", event("{" + secretEcho), rudy.InvalidResponse},
		{"事件型別不符", event(`"` + secretEcho + `"`), rudy.InvalidResponse},
		{"沒有事件就結束", emit(), rudy.Unavailable},
		{"只有心跳就結束", func(c *call) { c.stream().write(": ping\n\n") }, rudy.Unavailable},
		{"開啟後斷線", func(c *call) { c.stream(); abort() }, rudy.Unavailable},
		{"標頭前斷線", func(c *call) { c.drop() }, rudy.Unavailable},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			each(t, func(t *testing.T, b binding) {
				failStream(t, b, c.h, nil, rudy.StatusUnknown, c.kind)
			})
		})
	}
}

func TestStreamRedirect(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, b binding) {
		trap := newFake(t, b)
		failStream(t, b, func(c *call) { http.Redirect(c.w, c.r, trap.endpoint()+"/message:stream", 307) },
			func(s *rudy.Source) {
				s.Network.PrivateHTTPEndpoints = append(s.Network.PrivateHTTPEndpoints, trap.endpoint())
			}, rudy.StatusUnknown, rudy.EndpointDenied)
		trap.assertNoConnections(t)
	})
}

// ---- 期限與閒置 ----

// 收到標頭前採 Send 期限。
func TestStreamHeaderTimeout(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, b binding) {
		failStream(t, b, func(c *call) { c.hang() }, func(s *rudy.Source) {
			s.Timeouts.Send, s.Timeouts.StreamIdle = 400*time.Millisecond, 10*time.Second
		}, rudy.StatusUnknown, rudy.Timeout)
	})
}

func TestStreamIdleBeforeTask(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, b binding) {
		failStream(t, b, func(c *call) { c.stream(); c.hang() }, func(s *rudy.Source) {
			s.Timeouts.StreamIdle = 400 * time.Millisecond
		}, rudy.StatusUnknown, rudy.Timeout)
	})
}

// 任何收到的位元組都算活動，標頭後不再受 Send 期限限制。
func TestStreamActivity(t *testing.T) {
	t.Parallel()
	done := statusEvent("TASK_STATE_COMPLETED", "")
	const tick = 150 * time.Millisecond
	cases := map[string]handler{
		"心跳": func(c *call) {
			s := c.stream()
			s.send(taskEvent("TASK_STATE_WORKING"))
			for range 16 {
				time.Sleep(tick)
				s.write(": ping\n\n")
			}
			s.send(done)
		},
		"分段傳送單一事件": func(c *call) {
			s := c.stream()
			raw := "data: " + s.envelope(done) + "\n\n"
			size := len(raw)/16 + 1
			for len(raw) > 0 {
				time.Sleep(tick)
				n := min(size, len(raw))
				s.write(raw[:n])
				raw = raw[n:]
			}
		},
		"標頭慢於閒置期限": func(c *call) {
			time.Sleep(1200 * time.Millisecond)
			c.stream().send(done)
		},
	}
	for name, h := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			each(t, func(t *testing.T, b binding) {
				r := runStream(t, b, h, func(s *rudy.Source) {
					s.Timeouts.StreamIdle = 900 * time.Millisecond
					s.Timeouts.Send = 1800 * time.Millisecond
				}, nil)
				if r.err != nil {
					t.Fatalf("Stream: %v", r.err)
				}
				assertStatus(t, r.res.Status, rudy.StatusCompleted)
			})
		})
	}
}

// ---- 取得任務後中斷 ----

// interrupted 核對取得任務識別碼後的中斷：保留狀態與紀錄，不含 UnknownOutcome。
func interrupted(t *testing.T, b binding, h handler, edit func(*rudy.Source), events int, kinds ...rudy.ErrorKind) streamRun {
	t.Helper()
	r := runStream(t, b, h, edit, nil)
	assertKinds(t, r.err, kinds...)
	assertNoLeak(t, r.err)
	assertRecord(t, r.res, r.record(rudy.StatusAccepted))
	if len(r.rec.events) != events || len(r.rec.tasks) != 1 {
		t.Errorf("事件 %d 個（預期 %d）、OnTask %d 次", len(r.rec.events), events, len(r.rec.tasks))
	}
	return r
}

func TestStreamInterrupted(t *testing.T) {
	t.Parallel()
	working := taskEvent("TASK_STATE_WORKING")
	after := func(write func(s *sse)) handler {
		return func(c *call) {
			s := c.stream()
			s.send(working)
			write(s)
		}
	}
	event := func(payload string) handler { return after(func(s *sse) { s.send(payload); s.c.hang() }) }
	other := func(payload string) handler {
		return event(strings.Replace(payload, taskID, "task-other", 1))
	}
	cases := []struct {
		name string
		h    handler
		edit func(*rudy.Source)
		kind rudy.ErrorKind
	}{
		{"提前結束", emit(working), nil, rudy.Unavailable},
		{"斷線", after(func(*sse) { abort() }), nil, rudy.Unavailable},
		{"事件送到一半斷線", after(func(s *sse) { s.write(`data: {"statusUpdate":{"taskId":"` + secretEcho); abort() }), nil, rudy.Unavailable},
		{"閒置", after(func(s *sse) { s.c.hang() }), func(s *rudy.Source) { s.Timeouts.StreamIdle = 400 * time.Millisecond }, rudy.Timeout},
		{"事件不是 JSON", after(func(s *sse) { s.write("data: {" + secretEcho + "\n\n"); s.c.hang() }), nil, rudy.InvalidResponse},
		{"事件同時有兩種", event(`{"task":` + taskJSON(taskID, "TASK_STATE_COMPLETED") + `,"statusUpdate":{"taskId":"` + taskID + `","status":{"state":"TASK_STATE_COMPLETED"}}}`), nil, rudy.InvalidResponse},
		{"其他任務的快照", other(taskEvent("TASK_STATE_COMPLETED")), nil, rudy.InvalidResponse},
		{"其他任務的狀態", other(statusEvent("TASK_STATE_COMPLETED", "")), nil, rudy.InvalidResponse},
		{"其他任務的成果", other(artifactEvent("a1", false, textPart(secretEcho))), nil, rudy.InvalidResponse},
		{"整體期限", after(func(s *sse) {
			for s.c.r.Context().Err() == nil {
				time.Sleep(100 * time.Millisecond)
				s.write(": ping\n\n")
			}
		}), func(s *rudy.Source) { s.Timeouts.Wait = 900 * time.Millisecond }, rudy.Timeout},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			each(t, func(t *testing.T, b binding) {
				r := interrupted(t, b, c.h, c.edit, 1, c.kind)
				assertOutput(t, r.res, "", "", "")
			})
		})
	}
}

// 中斷前已收到的成果仍在結果中。
func TestStreamInterruptedKeepsStatus(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, b binding) {
		r := interrupted(t, b, emit(taskEvent("TASK_STATE_SUBMITTED"), statusEvent("TASK_STATE_WORKING", ""),
			artifactEvent("a1", false, textPart("甲"))), nil, 3, rudy.Unavailable)
		assertMetadata(t, r.res, "a2a.state", `"TASK_STATE_WORKING"`)
	})
}

func TestStreamErrorEventAfterTask(t *testing.T) {
	t.Parallel()
	for code, kind := range map[int]rudy.ErrorKind{-32004: rudy.UnsupportedCapability, -32603: rudy.Unavailable, -32001: rudy.InvalidRequest, -31401: rudy.AuthenticationFailed} {
		t.Run(kind.Error(), func(t *testing.T) {
			t.Parallel()
			interrupted(t, jsonRPC, func(c *call) {
				s := c.stream()
				s.send(taskEvent("TASK_STATE_WORKING"))
				s.write(rpcErrorEvent(c, code, ""))
				c.hang()
			}, nil, 1, kind)
		})
	}
}

// 呼叫端取消為 context.Canceled，不送取消。
func TestStreamCallerCancel(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, b binding) {
		for _, fromCallback := range []bool{true, false} {
			f := newStreamFake(t, b, emitHang(taskEvent("TASK_STATE_WORKING")))
			source := f.source()
			ctx, cancel := context.WithCancel(testContext(t))
			defer cancel()
			rec := &recorder{onEvent: func(int) error {
				if fromCallback {
					cancel()
				} else {
					time.AfterFunc(200*time.Millisecond, cancel)
				}
				return nil
			}}
			start := time.Now()
			res, err := newClient(t, source).Stream(ctx, newRequest(), rec.options())
			if !errors.Is(err, context.Canceled) || time.Since(start) > 3*time.Second {
				t.Errorf("err=%v 耗時 %v", err, time.Since(start))
			}
			assertKinds(t, err)
			assertRecord(t, res, wantRecord(source, newRequest(), taskID, "", b.protocol, rudy.StatusAccepted))
			f.assertStreamCounts(t, 1, 1, 0)
		}
	})
}

func TestStreamCallerCancelBeforeTask(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, b binding) {
		ctx, cancel := context.WithCancel(testContext(t))
		defer cancel()
		f := newStreamFake(t, b, func(c *call) { c.stream(); cancel(); c.hang() })
		source := f.source()
		res, err := newClient(t, source).Stream(ctx, newRequest(), rudy.RunOptions{})
		assertKinds(t, err, rudy.UnknownOutcome)
		if !errors.Is(err, context.Canceled) {
			t.Errorf("err = %v", err)
		}
		assertRecord(t, res, wantRecord(source, newRequest(), "", "", b.protocol, rudy.StatusUnknown))
		f.assertStreamCounts(t, 1, 1, 0)
	})
}

func TestStreamCallerDeadline(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, b binding) {
		f := newStreamFake(t, b, emitHang(taskEvent("TASK_STATE_WORKING")))
		source := f.source()
		source.Timeouts.Wait = 15 * time.Second
		client := newClient(t, source)
		if _, err := client.Discover(testContext(t)); err != nil {
			t.Fatalf("Discover: %v", err)
		}
		ctx, cancel := context.WithTimeout(t.Context(), 900*time.Millisecond)
		defer cancel()
		res, err := client.Stream(ctx, newRequest(), rudy.RunOptions{})
		assertKinds(t, err, rudy.Timeout)
		assertRecord(t, res, wantRecord(source, newRequest(), taskID, "", b.protocol, rudy.StatusAccepted))
		f.assertStreamCounts(t, 1, 1, 0)
	})
}

// ---- 回呼失敗 ----

var errCallback = errors.New("synthetic callback failure")

func TestStreamCallbackFailure(t *testing.T) {
	t.Parallel()
	payloads := []string{taskEvent("TASK_STATE_WORKING"), artifactEvent("a1", false, textPart("甲")), statusEvent("TASK_STATE_COMPLETED", "")}
	cases := map[string]struct {
		rec    func() *recorder
		events int
		status rudy.Status
		text   string
	}{
		"OnTask": {func() *recorder { return &recorder{onTask: func() error { return errCallback }} }, 0, rudy.StatusAccepted, ""},
		"首個事件":   {failAt(1), 1, rudy.StatusAccepted, ""},
		"成果事件":   {failAt(2), 2, rudy.StatusAccepted, "甲"},
		"結束事件":   {failAt(3), 3, rudy.StatusCompleted, "甲"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			each(t, func(t *testing.T, b binding) {
				r := runStream(t, b, emitHang(payloads...), nil, c.rec())
				if r.err != errCallback {
					t.Errorf("須原樣回傳回呼錯誤：%v", r.err)
				}
				assertRecord(t, r.res, r.record(c.status))
				if len(r.rec.events) != c.events || r.res.Text != c.text {
					t.Errorf("事件 %d 個 Text=%q", len(r.rec.events), r.res.Text)
				}
			})
		})
	}
}

func failAt(n int) func() *recorder {
	return func() *recorder {
		return &recorder{onEvent: func(i int) error {
			if i == n {
				return errCallback
			}
			return nil
		}}
	}
}

func TestStreamMessageCallbackFailure(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, b binding) {
		r := runStream(t, b, emit(messageEvent), nil, failAt(1)())
		if r.err != errCallback {
			t.Errorf("err = %v", r.err)
		}
		assertStatus(t, r.res.Status, rudy.StatusCompleted)
		if r.res.Task != nil {
			t.Error("立即訊息不得附任務")
		}
	})
}

func TestConcurrentStream(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, b binding) {
		f := newStreamFake(t, b, emit(taskEvent("TASK_STATE_WORKING"), artifactEvent("a1", false, textPart("甲")), statusEvent("TASK_STATE_COMPLETED", "")))
		client := newClient(t, f.source())
		ctx := testContext(t)
		var wg sync.WaitGroup
		for range 6 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				var rec recorder
				res, err := client.Stream(ctx, newRequest(), rec.options())
				if err != nil || res.Text != "甲" || len(rec.events) != 3 {
					t.Errorf("text=%q events=%d err=%v", res.Text, len(rec.events), err)
				}
			}()
		}
		wg.Wait()
		if n := len(f.ops(opStream)); n != 6 {
			t.Errorf("串流 %d 次", n)
		}
	})
}
