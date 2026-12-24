package rudytest

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"time"
)

type faultKind int

const (
	faultNone faultKind = iota
	faultStatus
	faultDisconnect
	faultLose
	faultStall
	faultMalformed
	faultInterrupt
)

// Fault 是一次請求的故障，錯誤本文依各服務的協定產生。
type Fault struct {
	kind   faultKind
	status int
	retry  time.Duration
	events int
}

// RateLimited 回 429。retryAfter 大於零時附上 Retry-After，以秒進位。
func RateLimited(retryAfter time.Duration) Fault {
	return Fault{kind: faultStatus, status: http.StatusTooManyRequests, retry: retryAfter}
}

// Unavailable 回 503。
func Unavailable() Fault { return Fault{kind: faultStatus, status: http.StatusServiceUnavailable} }

// Unauthorized 回 401。
func Unauthorized() Fault { return Fault{kind: faultStatus, status: http.StatusUnauthorized} }

// Forbidden 回 403。
func Forbidden() Fault { return Fault{kind: faultStatus, status: http.StatusForbidden} }

// Disconnect 收到請求後未處理即中斷連線。
func Disconnect() Fault { return Fault{kind: faultDisconnect} }

// LoseResponse 完整處理請求後中斷連線，不回覆。任務或子專案已經建立。
func LoseResponse() Fault { return Fault{kind: faultLose} }

// Stall 不處理也不回覆，直到用戶端中斷。
func Stall() Fault { return Fault{kind: faultStall} }

// Malformed 不處理請求，以成功狀態回覆無法解析的本文。
func Malformed() Fault { return Fault{kind: faultMalformed} }

// Interrupt 處理請求，送出指定數量的串流事件後中斷連線。用於非串流請求時等同 LoseResponse。
func Interrupt(events int) Fault { return Fault{kind: faultInterrupt, events: max(events, 0)} }

// inject 產生不需處理請求的故障。
func (s *Server) inject(x *exchange, fault Fault) {
	switch fault.kind {
	case faultStatus:
		if fault.retry > 0 {
			seconds := (fault.retry-1)/time.Second + 1
			x.w.Header().Set("Retry-After", strconv.FormatInt(int64(seconds), 10))
		}
		s.service.fail(x, fault.status)
	case faultMalformed:
		x.reply(http.StatusOK, "application/json", []byte("{"))
	case faultStall:
		select {
		case <-x.Context().Done():
		case <-s.done:
		}
		panic(http.ErrAbortHandler)
	default:
		panic(http.ErrAbortHandler)
	}
}

// exchange 是一次請求與回覆。回覆前須已完成狀態變更，因為故障會在此中斷連線。
type exchange struct {
	*http.Request
	w     http.ResponseWriter
	op    Operation
	body  []byte
	fault Fault
	sent  int

	// 以下由 A2A 與 Corgi 的 classify 填入。
	rpc     json.RawMessage // JSON-RPC 請求識別碼，HTTP+JSON 為 nil。
	params  []byte          // 送件內容。
	target  string          // 任務、別名或子專案。
	alias   string
	project string
	receipt bool // 已協商執行回條。
	usage   bool // 已協商任務用量。
}

func (x *exchange) reply(status int, contentType string, body []byte) {
	if x.fault.kind != faultNone {
		panic(http.ErrAbortHandler)
	}
	x.w.Header().Set("Content-Type", contentType)
	x.w.WriteHeader(status)
	x.w.Write(body)
}

// open 送出串流標頭。
func (x *exchange) open() {
	if x.fault.kind == faultLose {
		panic(http.ErrAbortHandler)
	}
	x.w.Header().Set("Content-Type", "text/event-stream")
	x.w.Header().Set("Cache-Control", "no-cache")
	x.w.WriteHeader(http.StatusOK)
	x.flush()
}

// event 送出一筆事件。資料含換行時分成多行，接收端會以換行接回。
func (x *exchange) event(name string, data []byte) {
	if name != "" {
		io.WriteString(x.w, "event: "+name+"\n")
	}
	for line := range bytes.SplitSeq(data, []byte("\n")) {
		io.WriteString(x.w, "data: "+string(line)+"\n")
	}
	io.WriteString(x.w, "\n")
	x.sent++
	x.flush()
}

// finish 結束串流。排定中斷但事件數不足時仍須中斷，不送正常結尾。
func (x *exchange) finish(tail string) {
	if x.fault.kind == faultInterrupt {
		panic(http.ErrAbortHandler)
	}
	io.WriteString(x.w, tail)
}

func (x *exchange) flush() {
	x.w.(http.Flusher).Flush()
	if x.fault.kind == faultInterrupt && x.sent >= x.fault.events {
		panic(http.ErrAbortHandler)
	}
}

type object = map[string]any

// marshal 只用於本套件組成的內容，失敗即為程式錯誤。
func marshal(v any) []byte {
	raw, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return raw
}
