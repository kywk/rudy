package retry

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/kywk/rudy"
)

func TestAttempts(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		for _, tc := range []struct {
			op    Operation
			limit *int
			want  int
		}{
			{Discover, nil, 3}, {Query, nil, 3}, {PublicKey, nil, 3}, {Query, new(0), 1}, {Discover, new(3), 4},
			{Inference, nil, 1}, {Send, nil, 1}, {CreateProject, nil, 1}, {CancelTask, nil, 1},
		} {
			p := Policy{MaxReadRetries: tc.limit, jitter: func(d time.Duration) time.Duration { return d / 2 }}
			start := time.Now()
			calls := 0
			err := p.Do(t.Context(), tc.op, func(ctx context.Context) error {
				want := 150 * time.Millisecond * ((1 << calls) - 1)
				if elapsed := time.Since(start); elapsed != want {
					t.Fatalf("attempt %d at %v, want %v", calls, elapsed, want)
				}
				calls++
				return HTTP(429, "limit", "trace", "")
			})
			if calls != tc.want || !errors.Is(err, rudy.RateLimited) {
				t.Fatalf("%v: %d calls, %v", tc.op, calls, err)
			}
		}
	})
}

func TestRetryAfter(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		for i := range 2 {
			start := time.Now()
			hint := "2"
			if i == 1 {
				hint = start.Add(2 * time.Second).UTC().Format(http.TimeFormat)
			}
			calls := 0
			err := (Policy{}).Do(t.Context(), Query, func(context.Context) error {
				calls++
				if calls == 1 {
					return HTTP(503, "busy", "req-1", hint)
				}
				return nil
			})
			if err != nil || calls != 2 || time.Since(start) != 2*time.Second {
				t.Fatalf("hint %q: %d calls, %v", hint, calls, err)
			}
		}
	})
}

func TestBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
		defer cancel()
		start := time.Now()
		calls := 0
		err := (Policy{}).Do(ctx, Query, func(ctx context.Context) error {
			calls++
			time.Sleep(time.Second)
			return HTTP(429, "limit", "req-2", "2")
		})
		var detail *rudy.Error
		if calls != 1 || time.Since(start) != time.Second || !errors.As(err, &detail) || detail.HTTPStatus != 429 || detail.SourceCode != "limit" || detail.TraceID != "req-2" || detail.RetryAfter == nil || *detail.RetryAfter != 2*time.Second {
			t.Fatalf("budget: %d calls, %#v", calls, detail)
		}
	})
}

func TestDeadlinesAndLostResponse(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		for _, tc := range []struct {
			op      Operation
			seconds int
		}{{Discover, 30}, {Query, 30}, {Inference, 120}, {Send, 30}} {
			start := time.Now()
			calls := 0
			err := (Policy{}).Do(t.Context(), tc.op, func(ctx context.Context) error {
				calls++
				<-ctx.Done()
				return ctx.Err()
			})
			if calls != 1 || !errors.Is(err, rudy.Timeout) || !errors.Is(err, context.DeadlineExceeded) || time.Since(start) != time.Duration(tc.seconds)*time.Second {
				t.Fatalf("%v: %d calls, %v", tc.op, calls, err)
			}
		}
		record := rudy.TaskRecord{MessageID: "m", SourceVersion: "v1", Status: rudy.StatusNotSent}
		cause := fmt.Errorf("secret: %w", HTTP(504, "gateway_timeout", "req-3", "5"))
		lost, err := LostResponse(record, cause)
		var detail *rudy.Error
		if !errors.Is(err, rudy.UnknownOutcome) || !errors.Is(err, rudy.Timeout) || !errors.As(err, &detail) ||
			detail.HTTPStatus != 504 || detail.TraceID != "req-3" || detail.SourceCode != "gateway_timeout" ||
			detail.RetryAfter == nil || *detail.RetryAfter != 5*time.Second || strings.Contains(err.Error()+detail.Reason, "secret") {
			t.Fatalf("lost response error: %#v", detail)
		}
		if lost.Status != rudy.StatusUnknown || lost.Task.Status != lost.Status || lost.Task.MessageID != "m" {
			t.Fatal("lost message")
		}
		record.TaskID = "task"
		record.Status = rudy.StatusAccepted
		known, err := LostResponse(record, cause)
		if !errors.Is(err, rudy.Timeout) || errors.Is(err, rudy.UnknownOutcome) || known.Status != record.Status || known.TaskID != "task" || *known.Task != record {
			t.Fatal("changed accepted task")
		}
	})
}

func TestStreamAndWait(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := Policy{Timeouts: rudy.Timeouts{Wait: 2 * time.Minute}}
		ctx, cancel := p.WaitContext(t.Context())
		defer cancel()
		stream, activity, stop := p.StreamContext(ctx)
		defer stop()
		start := time.Now()
		time.Sleep(50 * time.Second)
		activity()
		<-stream.Done()
		if !errors.Is(context.Cause(stream), context.DeadlineExceeded) || time.Since(start) != 110*time.Second || ctx.Err() != nil {
			t.Fatal("idle deadline")
		}
		if err := Wait(ctx, time.Minute); !errors.Is(err, rudy.Timeout) || time.Since(start) != 2*time.Minute {
			t.Fatal("wait deadline")
		}
	})
}

func TestCancelBackoff(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		time.AfterFunc(time.Second, cancel)
		calls := 0
		start := time.Now()
		err := (Policy{}).Do(ctx, Query, func(context.Context) error {
			calls++
			return HTTP(503, "", "", "5")
		})
		if !errors.Is(err, context.Canceled) || calls != 1 || time.Since(start) != time.Second {
			t.Fatalf("%d calls, %v", calls, err)
		}
	})
}

func TestClassification(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want rudy.ErrorKind
	}{
		{rudy.InvalidConfig, rudy.InvalidConfig}, {HTTP(400, "", "", ""), rudy.InvalidRequest},
		{HTTP(401, "", "", ""), rudy.AuthenticationFailed}, {HTTP(403, "", "", ""), rudy.PermissionDenied},
		{rudy.EndpointDenied, rudy.EndpointDenied}, {HTTP(501, "", "", ""), rudy.UnsupportedCapability},
		{HTTP(429, "limit", "", "0"), rudy.RateLimited}, {HTTP(429, "insufficient_quota", "", ""), rudy.QuotaExceeded},
		{context.DeadlineExceeded, rudy.Timeout}, {&url.Error{URL: "secret", Err: io.ErrUnexpectedEOF}, rudy.Unavailable},
		{errors.New("secret"), rudy.InvalidResponse}, {rudy.VerificationFailed, rudy.VerificationFailed}, {rudy.UnknownOutcome, rudy.UnknownOutcome},
	} {
		err := Classify(fmt.Errorf("secret: %w", tc.err))
		var detail *rudy.Error
		if !errors.Is(err, tc.want) || !errors.As(err, &detail) || strings.Contains(err.Error()+detail.Reason, "secret") || detail.Reason == "" {
			t.Fatalf("want %v, got %#v", tc.want, detail)
		}
		if !temporary(err) {
			calls := 0
			(Policy{}).Do(t.Context(), Query, func(context.Context) error { calls++; return err })
			if calls != 1 {
				t.Fatal("retried permanent error")
			}
		}
	}
	bad := HTTP(429, "Bearer secret", "https://secret", "-1")
	if bad.TraceID != "" || bad.SourceCode != "" || bad.RetryAfter != nil {
		t.Fatal("unsafe metadata")
	}
}

func TestPoll(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		var at []time.Duration
		err := Poll(t.Context(), func() (bool, error) {
			at = append(at, time.Since(start))
			return len(at) == 9, nil
		})
		want := []time.Duration{0, 250, 750, 1750, 3750, 7750, 15750, 25750, 35750} // 毫秒，間隔上限 10 秒。
		for i := range want {
			want[i] *= time.Millisecond
		}
		if err != nil || !slices.Equal(at, want) {
			t.Errorf("%v, %v", at, err)
		}

		// 完成或失敗後立即返回，等待期間可中斷。
		cause := errors.New("synthetic")
		start = time.Now()
		if err := Poll(t.Context(), func() (bool, error) { return false, cause }); err != cause || time.Since(start) != 0 {
			t.Errorf("%v，經過 %v", err, time.Since(start))
		}
		ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
		defer cancel()
		calls := 0
		if err := Poll(ctx, func() (bool, error) { calls++; return false, nil }); !errors.Is(err, rudy.Timeout) || calls != 2 {
			t.Errorf("%v，呼叫 %d 次", err, calls)
		}
	})
}
