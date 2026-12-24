package a2a

import (
	"bufio"
	"context"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/kywk/rudy"
	"github.com/kywk/rudy/internal/retry"
)

// 各種換行、心跳與多行 data 都還原為同一份原文。
func TestStreamFraming(t *testing.T) {
	for name, test := range map[string]struct {
		in   string
		want []string
	}{
		"LF":       {": ping\n\ndata: {\"a\": 1}\n\nid: 1\nevent: x\ndata:{\"b\":2}\n\n", []string{`{"a": 1}`, `{"b":2}`}},
		"CRLF":     {"\ufeffdata: {\"a\":1}\r\n\r\ndata: {\"b\":2}\r\n\r\n", []string{`{"a":1}`, `{"b":2}`}},
		"CR":       {"data: {\"a\":1}\r\rdata: {\"b\":2}\r\r", []string{`{"a":1}`, `{"b":2}`}},
		"多行":       {"data: {\ndata: \"a\":1}\n\n", []string{"{\n\"a\":1}"}},
		"結尾沒有空行":   {"data: {\"a\":1}", []string{`{"a":1}`}},
		"結尾不完整的事件": {"data: {\"a\":1}\n\ndata: {\"b\"", []string{`{"a":1}`}},
	} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithCancelCause(context.Background())
			s := &Stream{ctx: ctx, cancel: cancel, policy: retry.Policy{},
				ex: &exchange{status: 200, header: http.Header{}, events: io.NopCloser(iotest.OneByteReader(strings.NewReader(test.in)))}}
			defer s.Close()
			s.lines = bufio.NewScanner(activeReader{s})
			s.lines.Split(splitLines())
			var got []string
			for {
				data, err := s.read()
				if err != nil {
					break
				}
				got = append(got, string(data))
			}
			if !slices.Equal(got, test.want) {
				t.Fatalf("%q", got)
			}
		})
	}
}

func TestAssembly(t *testing.T) {
	const working = `"status":{"state":"TASK_STATE_WORKING"}`
	update := func(artifact, more string) string {
		return `{"artifactUpdate":{"taskId":"t","artifact":` + artifact + more + `}}`
	}
	first, second := update(`{"artifactId":"a","name":"<n>","parts":[{"text":"x"}]}`, ""), update(`{"artifactId":"b","parts":[{"data": {"n": 1.0} }]}`, "")
	for name, test := range map[string]struct {
		events          []string
		ok, done        bool
		status          rudy.Status
		text, data, raw string
	}{
		"接續": {[]string{first, second, update(`{"artifactId":"a","parts":[{"text": "y"}]}`, `,"append":true`)}, true, false, rudy.StatusAccepted,
			"xy", `{"n": 1.0}`, `[{"artifactId":"a","name":"<n>","parts":[{"text":"x"},{"text": "y"}]},{"artifactId":"b","parts":[{"data": {"n": 1.0} }]}]`},
		"取代且維持順序": {[]string{first, second, update(`{"artifactId":"a","parts":[{"text":"z"}]}`, "")}, true, false, rudy.StatusAccepted,
			"z", `{"n": 1.0}`, `[{"artifactId":"a","parts":[{"text":"z"}]},{"artifactId":"b","parts":[{"data": {"n": 1.0} }]}]`},
		"任務事件取代全部": {[]string{first, second, `{"task":{"id":"t",` + working + `,"artifacts": [ {"parts":[{"text":"w"}]} ]}}`}, true, false, rudy.StatusAccepted,
			"w", "", `[ {"parts":[{"text":"w"}]} ]`},
		"結束事件沒有成果": {[]string{first, `{"task":{"id":"t","status":{"state":"TASK_STATE_COMPLETED"}}}`}, true, true, rudy.StatusCompleted,
			"x", "", `[{"artifactId":"a","name":"<n>","parts":[{"text":"x"}]}]`},
		"任務中的訊息不代表完成": {[]string{first, `{"message":{"taskId":"t","parts":[{"text":"m"}]}}`}, true, false, rudy.StatusAccepted,
			"x", "", `[{"artifactId":"a","name":"<n>","parts":[{"text":"x"}]}]`},
		"其他任務": {[]string{first, `{"statusUpdate":{"taskId":"u","status":{"state":"TASK_STATE_COMPLETED"}}}`}, false, false, rudy.StatusAccepted,
			"x", "", `[{"artifactId":"a","name":"<n>","parts":[{"text":"x"}]}]`},
		"成果格式錯誤仍保留狀態": {[]string{first, `{"task":{"id":"t","status":{"state":"TASK_STATE_COMPLETED"},"artifacts":[{"artifactId":1,"parts":[{"text":"q"}]}]}}`}, false, true, rudy.StatusCompleted,
			"q", "", `[{"artifactId":1,"parts":[{"text":"q"}]}]`},
		"首筆狀態不明仍取得任務": {[]string{`{"task":{"id":"t","status":{"state":"NEW"}}}`}, false, false, rudy.StatusAccepted, "", "", ""},
		"狀態訊息":        {[]string{`{"statusUpdate":{"taskId":"t","status":{"state":"TASK_STATE_FAILED","message":{"parts":[{"text":"why"}]}}}}`}, true, true, rudy.StatusFailed, "why", "", ""},
	} {
		t.Run(name, func(t *testing.T) {
			a := assembly{base: NewResult(rudy.StatusUnknown)}
			var ok bool
			for _, raw := range test.events {
				_, ok = a.apply([]byte(raw))
			}
			got := a.Result()
			if ok != test.ok || a.Done() != test.done || got.TaskID != "t" || got.Status != test.status || got.Text != test.text || string(got.Data) != test.data || string(got.RawOutput) != test.raw {
				t.Fatalf("%v %v %+v\n%s", ok, a.Done(), got, got.RawOutput)
			}
		})
	}
}

// 脈絡與時間戳沿用來源原文，缺少或格式不符時不採用遠端 metadata 的同名內容。
func TestTaskContext(t *testing.T) {
	const spoofed = `"metadata":{"a2a.state":"TASK_STATE_COMPLETED","a2a.contextId":"spoofed","a2a.timestamp":"spoofed"}`
	for name, test := range map[string]struct {
		events             []string
		context, timestamp string
	}{
		"任務": {[]string{`{"task":{"id":"t","contextId":"c\u002d1","status":{"state":"TASK_STATE_WORKING","timestamp":"2026-01-01T00:00:00Z"},` + spoofed + `}}`},
			`"c\u002d1"`, `"2026-01-01T00:00:00Z"`},
		"沒有提供": {[]string{`{"task":{"id":"t","status":{"state":"TASK_STATE_WORKING"},` + spoofed + `}}`}, "", ""},
		"不是字串": {[]string{`{"task":{"id":"t","contextId":1,"status":{"state":"TASK_STATE_WORKING","timestamp":null},` + spoofed + `}}`}, "", ""},
		"沒有狀態": {[]string{`{"task":{"id":"t","contextId":"c",` + spoofed + `}}`}, `"c"`, ""},
		"狀態事件更新時間": {[]string{
			`{"task":{"id":"t","contextId":"c","status":{"state":"TASK_STATE_WORKING","timestamp":"1"}}}`,
			`{"statusUpdate":{"taskId":"t","status":{"state":"TASK_STATE_COMPLETED","timestamp":"2"}}}`}, `"c"`, `"2"`},
		"新狀態沒有時間": {[]string{
			`{"task":{"id":"t","contextId":"c","status":{"state":"TASK_STATE_WORKING","timestamp":"1"}}}`,
			`{"statusUpdate":{"taskId":"t","contextId":"c","status":{"state":"TASK_STATE_COMPLETED"}}}`}, `"c"`, ""},
		"只有狀態事件": {[]string{`{"statusUpdate":{"taskId":"t","contextId":"c","status":{"state":"TASK_STATE_FAILED","timestamp":"1"}}}`}, `"c"`, `"1"`},
	} {
		t.Run(name, func(t *testing.T) {
			a := assembly{base: NewResult(rudy.StatusUnknown)}
			for _, raw := range test.events {
				a.apply([]byte(raw))
			}
			got := a.Result()
			if name == "沒有狀態" && (got.Status != rudy.StatusAccepted || got.Metadata["a2a.state"] != nil) {
				t.Errorf("採用遠端 metadata 的狀態：%+v", got)
			}
			for key, want := range map[string]string{"a2a.contextId": test.context, "a2a.timestamp": test.timestamp} {
				if raw, ok := got.Metadata[key]; string(raw) != want || ok != (want != "") {
					t.Errorf("%s = %s, want %s", key, raw, want)
				}
			}
		})
	}
}
