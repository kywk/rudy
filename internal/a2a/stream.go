package a2a

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"math"

	sdk "github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2aclient"
	"github.com/kywk/rudy"
	"github.com/kywk/rudy/internal/retry"
	"github.com/kywk/rudy/internal/transport"
)

// errIdle 只作為取消原因，用來區分閒置逾時與呼叫端取消。
var errIdle = errors.New("stream idle")

// Stream 是已開啟的事件串流，不可並行使用，結束時須呼叫 Close。
type Stream struct {
	assembly
	ex       *exchange
	protocol rudy.Protocol
	policy   retry.Policy
	ctx      context.Context
	cancel   context.CancelCauseFunc
	lines    *bufio.Scanner
	active   func()
}

// Stream 送出一次工作並取得事件串流。ctx 只限制到收到標頭為止，live 限制整個串流。
// 失敗時 Status 的意義同 call。
func (c *Client) Stream(ctx, live context.Context, policy retry.Policy, target rudy.Target, req rudy.Request) (*Stream, rudy.Status, error) {
	return c.open(ctx, live, policy, target.Protocol, NewResult(rudy.StatusUnknown), func(ctx context.Context, t a2aclient.Transport) {
		for range t.SendStreamingMessage(ctx, version(), sendRequest(target.Tenant, req)) {
		}
	})
}

// Subscribe 重新訂閱原任務，只接受該任務的事件。
func (c *Client) Subscribe(ctx, live context.Context, policy retry.Policy, target rudy.Target, record rudy.TaskRecord) (*Stream, error) {
	if !contained(target, record.TaskID) {
		return nil, rudy.EndpointDenied
	}
	base := NewResult(record.Status)
	base.TaskID = record.TaskID
	s, _, err := c.open(ctx, live, policy, target.Protocol, base, func(ctx context.Context, t a2aclient.Transport) {
		for range t.SubscribeToTask(ctx, version(), &sdk.SubscribeToTaskRequest{Tenant: target.Tenant, ID: sdk.TaskID(record.TaskID)}) {
		}
	})
	return s, err
}

func (c *Client) open(ctx, live context.Context, policy retry.Policy, protocol rudy.Protocol, base rudy.Result, send func(context.Context, a2aclient.Transport)) (*Stream, rudy.Status, error) {
	live, cancel := context.WithCancelCause(live)
	unhook := context.AfterFunc(ctx, func() { cancel(nil) })
	request, ex := observe(transport.Streaming(live))
	ex.streaming = true
	send(request, c.transport(protocol))
	if ex.events == nil {
		defer cancel(nil)
		defer unhook()
		payload, status, err := ex.payload(ctx, protocol)
		if err == nil && protocol != rudy.A2AJSONRPC {
			status, err = ex.restFault(payload)
		}
		if err == nil {
			status, err = rudy.StatusUnknown, ex.fail(rudy.InvalidResponse, "")
		}
		return nil, status, err
	}
	s := &Stream{assembly: assembly{base: base}, ex: ex, protocol: protocol, policy: policy, ctx: live, cancel: cancel}
	if !unhook() {
		// 取得標頭的同時期限已到，連線正在取消。
		s.Close()
		return nil, rudy.StatusUnknown, ctx.Err()
	}
	s.lines = bufio.NewScanner(activeReader{s})
	s.lines.Buffer(nil, math.MaxInt)
	s.lines.Split(splitLines())
	return s, rudy.StatusAccepted, nil
}

// restFault 分類 HTTP+JSON 成功回應或事件中的錯誤物件，沒有時回傳 nil。
func (ex *exchange) restFault(body []byte) (rudy.Status, error) {
	var in struct {
		Error json.RawMessage `json:"error"`
	}
	if json.Unmarshal(body, &in) != nil || absent(in.Error) {
		return rudy.StatusUnknown, nil
	}
	if !Distinct(body) || !Unambiguous(in.Error) {
		return rudy.StatusUnknown, ex.fail(rudy.InvalidResponse, "")
	}
	return ex.fault(restReason(body))
}

// Close 中斷連線，不影響遠端任務。
func (s *Stream) Close() {
	s.cancel(nil)
	s.ex.events.Close()
}

// Next 等待並彙整下一筆事件。發生錯誤時不可再呼叫，Result 仍為最後確認的內容。
func (s *Stream) Next() (rudy.Event, error) {
	raw, err := s.read()
	if err != nil {
		return rudy.Event{}, err
	}
	status := rudy.StatusUnknown
	if s.protocol == rudy.A2AJSONRPC {
		raw, status, err = s.ex.rpcResult(raw)
	} else {
		status, err = s.ex.restFault(raw)
	}
	if err != nil {
		if s.base.TaskID == "" {
			s.base.Status = status
		}
		return rudy.Event{}, err
	}
	event, ok := s.apply(raw)
	if !ok {
		return rudy.Event{}, s.ex.fail(rudy.InvalidResponse, "")
	}
	return event, nil
}

// activeReader 在收到任何位元組時回報活動，SSE 註解形式的心跳也計入。
type activeReader struct{ *Stream }

func (r activeReader) Read(p []byte) (int, error) {
	n, err := r.ex.events.Read(p)
	if n > 0 {
		r.active()
	}
	return n, err
}

// read 回傳下一筆 SSE 的 data 原文。只在等待來源時計算閒置，
// 呼叫端處理事件的時間不計入。
func (s *Stream) read() ([]byte, error) {
	if err := s.interrupted(); err != nil {
		return nil, err
	}
	waiting, active, stop := s.policy.StreamContext(s.ctx)
	unhook := context.AfterFunc(waiting, func() { s.cancel(errIdle) })
	s.active = active
	defer func() { unhook(); stop() }()

	var data []byte
	for s.lines.Scan() {
		line := bytes.TrimPrefix(s.lines.Bytes(), []byte("\ufeff"))
		if len(line) == 0 && len(data) != 0 {
			return data, nil
		}
		value, ok := bytes.CutPrefix(line, []byte("data:"))
		if !ok {
			continue
		}
		if len(data) != 0 {
			data = append(data, '\n')
		}
		data = append(data, bytes.TrimPrefix(value, []byte(" "))...)
	}
	if err := s.interrupted(); err != nil {
		return nil, err
	}
	// 有些來源在最後一筆事件後直接關閉連線，沒有送出空行。
	// 巢狀過深的內容也交由解析回報格式錯誤，不當成連線中斷。
	if s.lines.Err() == nil && (json.Valid(data) || tooDeep(data)) {
		return data, nil
	}
	return nil, s.ex.fail(rudy.Unavailable, "")
}

func (s *Stream) interrupted() error {
	if context.Cause(s.ctx) == errIdle {
		return context.DeadlineExceeded
	}
	return s.ctx.Err()
}

// splitLines 接受 LF、CRLF 與 CR。CR 立即結束該行，隨後的 LF 於下次略過，
// 避免只用 CR 的來源延後交付。
func splitLines() bufio.SplitFunc {
	skip := false
	return func(data []byte, atEOF bool) (int, []byte, error) {
		start := 0
		if skip && len(data) > 0 {
			skip = false
			if data[0] == '\n' {
				start = 1
			}
		}
		rest := data[start:]
		if i := bytes.IndexAny(rest, "\r\n"); i >= 0 {
			skip = rest[i] == '\r'
			return start + i + 1, rest[:i], nil
		}
		if atEOF && len(rest) > 0 {
			return len(data), rest, nil
		}
		return start, nil, nil
	}
}
