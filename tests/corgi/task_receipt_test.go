// RU-15：三種回條政策、公鑰取得與離線位元組差異（A16）。
package corgi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/kywk/rudy"
	"github.com/kywk/rudy/rudytest"
)

// 三種政策的結果表。各情況都保留 completed、回條原文且不回錯誤。
func TestReceiptPolicies(t *testing.T) {
	t.Parallel()
	artifacts := func(value string) func(*rig) {
		return func(g *rig) {
			g.editTask(rudytest.Get, func(task fields) { task["artifacts"] = json.RawMessage(value) })
		}
	}
	// 以代理金鑰簽一份回條放入查件回覆。
	forged := func(taskID, out, value string) func(*rig) {
		return func(g *rig) {
			g.bothKeys()
			g.editTask(rudytest.Get, func(task fields) {
				task["artifacts"] = json.RawMessage(value)
				setMetadata(t, task, receiptURI, g.receipt(taskID, "agent-9", []byte(out)))
			})
		}
	}
	one := `[{"artifactId":"a","parts":[{"data":` + output + `}]}]`
	type result struct {
		status rudy.VerificationStatus
		reason string
	}
	ok := result{rudy.Verified, ""}
	bad := result{rudy.VerificationFailedStatus, "invalid_receipt"}
	for _, tc := range []struct {
		name      string
		receipt   rudytest.ReceiptState
		setup     func(*rig)
		required  result
		ifPresent result
		keys      int // 有回條且未停用時的公鑰請求數。
		present   bool
	}{
		{"有效", rudytest.ReceiptValid, nil, ok, ok, 1, true},
		{"缺少", rudytest.ReceiptMissing, nil,
			result{rudy.VerificationFailedStatus, "receipt_missing"}, result{rudy.Unverified, "receipt_missing"}, 0, false},
		{"摘要不符", rudytest.ReceiptTampered, nil, bad, bad, 1, true},
		{"位元組差異", rudytest.ReceiptValid, artifacts(`[{"artifactId":"a","parts":[{"data":{ "answer":42}}]}]`), bad, bad, 1, true},
		{"沒有 JSON 片段", rudytest.ReceiptValid, artifacts(`[{"artifactId":"a","parts":[{"text":"x"}]}]`), bad, bad, 1, true},
		{"沒有成果", rudytest.ReceiptValid, func(g *rig) {
			g.editTask(rudytest.Get, func(task fields) { delete(task, "artifacts") })
		}, bad, bad, 1, true},
		{"另有文字", rudytest.ReceiptValid, artifacts(`[{"artifactId":"a","parts":[{"data":` + output + `},{"text":"x"}]}]`),
			result{rudy.VerificationFailedStatus, "receipt_partial"}, result{rudy.Unverified, "receipt_partial"}, 1, true},
		{"符合第二個 JSON", rudytest.ReceiptValid, artifacts(`[{"artifactId":"b","parts":[{"data":0}]},{"artifactId":"a","parts":[{"data":` + output + `}]}]`),
			result{rudy.VerificationFailedStatus, "receipt_partial"}, result{rudy.Unverified, "receipt_partial"}, 1, true},
		{"另一把金鑰簽的有效回條", rudytest.ReceiptValid, forged("task-1", output, one), ok, ok, 1, true},
		{"任務不符", rudytest.ReceiptValid, forged("task-2", output, one), bad, bad, 1, true},
		{"無法辨認", rudytest.ReceiptValid, func(g *rig) {
			g.editTask(rudytest.Get, func(task fields) { setMetadata(t, task, receiptURI, `{"format":"later"}`) })
		}, bad, bad, 1, true},
		{"欄位與簽章內容不符", rudytest.ReceiptValid, func(g *rig) {
			g.editTask(rudytest.Get, func(task fields) {
				receipt := parse(t, metadata(t, task)[receiptURI])
				receipt["agentId"] = json.RawMessage(`"agent-2"`)
				setMetadata(t, task, receiptURI, string(compose(receipt)))
			})
		}, bad, bad, 1, true},
		{"公鑰集合為空", rudytest.ReceiptValid, func(g *rig) {
			g.set(rudytest.Keys, func(c *call) {
				if c.n == 1 {
					c.pass()
					return
				}
				c.send(200, "application/json", `{"keys":[]}`)
			})
		}, bad, bad, 1, true},
		{"公鑰取不到", rudytest.ReceiptValid, func(g *rig) {
			g.set(rudytest.Keys, func(c *call) {
				if c.n == 1 {
					c.pass()
					return
				}
				c.send(403, "application/problem+json", `{}`)
			})
		}, result{rudy.Unverified, "receipt_keys_unavailable"}, result{rudy.Unverified, "receipt_keys_unavailable"}, 1, true},
	} {
		for _, policy := range []rudy.ReceiptPolicy{"", rudy.ReceiptRequired, rudy.ReceiptIfPresent, rudy.ReceiptDisabled} {
			t.Run(tc.name+"/"+string(policy), func(t *testing.T) {
				t.Parallel()
				r := dataReply(output)
				r.Receipt = tc.receipt
				g := newRig(t, r)
				record := g.send("p")
				if tc.setup != nil {
					tc.setup(g)
				}
				source := g.source
				source.ReceiptPolicy = policy
				before := len(g.sentTokens(rudytest.Keys))
				res, err := newClient(t, source).Get(t.Context(), record)
				if err != nil {
					t.Fatal(err)
				}
				expect, keys := tc.required, tc.keys
				switch policy {
				case rudy.ReceiptIfPresent:
					expect = tc.ifPresent
				case rudy.ReceiptDisabled:
					expect, keys = result{rudy.Unverified, "receipt_disabled"}, 0
				}
				wantStatus(t, res, rudy.StatusCompleted)
				wantReceipt(t, res, expect.status, expect.reason)
				if got := len(g.sentTokens(rudytest.Keys)) - before; got != keys {
					t.Errorf("公鑰 %d 次，應為 %d", got, keys)
				}
				if (len(res.Receipt) != 0) != tc.present {
					t.Errorf("Receipt %q", res.Receipt)
				}
				if (res.Task.Target.AgentID != "") != (expect.status == rudy.Verified) {
					t.Errorf("AgentID %q", res.Task.Target.AgentID)
				}
			})
		}
	}
}

// 公鑰不跨操作快取，輪替後立即反映。
func TestReceiptKeysNotCached(t *testing.T) {
	t.Parallel()
	g := newRig(t)
	record := g.send("k")
	c := g.client()
	for i, tc := range []struct {
		rotated bool
		status  rudy.VerificationStatus
	}{{false, rudy.Verified}, {true, rudy.VerificationFailedStatus}, {false, rudy.Verified}} {
		g.set(rudytest.Keys, func(c *call) {
			if !tc.rotated {
				c.pass()
				return
			}
			raw, _ := json.Marshal(jwks(g.key))
			c.send(200, "application/json", string(raw))
		})
		res, err := c.Get(t.Context(), record)
		if err != nil || res.Verification.Status != tc.status {
			t.Errorf("第 %d 次：%+v, %v", i+1, res.Verification, err)
		}
	}
	if n := len(g.sentTokens(rudytest.Keys)); n != 4 { // 送件前一次，三次查件各一次。
		t.Errorf("公鑰 %d 次", n)
	}
}

// 公鑰採 Query 期限並可重試，仍只取得一份結果。
func TestReceiptKeysRetryAndDeadline(t *testing.T) {
	t.Parallel()
	g := newRig(t)
	record := g.send("k")
	rec := &recorder{}
	source := g.source
	source.Runtime.Observer = rec
	g.Fail(rudytest.Keys, rudytest.Unavailable(), rudytest.Unavailable())
	res, err := newClient(t, source).Get(t.Context(), record)
	if err != nil || res.Verification.Status != rudy.Verified || rec.got[0].Retries != 2 {
		t.Errorf("%+v, %v, %+v", res.Verification, err, rec.got)
	}
	g.set(rudytest.Keys, func(c *call) { c.hang() })
	source.Timeouts.Query = 300 * time.Millisecond
	source.Timeouts.Discover = time.Minute
	start := time.Now()
	res, err = newClient(t, source).Get(t.Context(), record)
	if err != nil || time.Since(start) > 2*time.Second {
		t.Fatalf("%v（%v）", err, time.Since(start))
	}
	wantReceipt(t, res, rudy.Unverified, "receipt_keys_unavailable")
}

func TestReceiptKeysCanceled(t *testing.T) {
	t.Parallel()
	g := newRig(t, dataReply(output))
	record := g.send("k")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	g.set(rudytest.Keys, func(c *call) { cancel(); c.hang() })
	res, err := g.client().Get(ctx, record)
	if err != nil {
		t.Fatalf("取公鑰期間取消不附錯誤：%v", err)
	}
	wantStatus(t, res, rudy.StatusCompleted)
	wantReceipt(t, res, rudy.Unverified, "receipt_keys_unavailable")
	if !bytes.Equal(res.Data, []byte(output)) || len(res.Receipt) == 0 {
		t.Errorf("%+v", res)
	}
}

// 查件要求協商回條與用量擴充，否則 Gateway 不附上。
func TestReceiptNegotiated(t *testing.T) {
	t.Parallel()
	g := newRig(t)
	g.mustGet("n")
	var h http.Header = g.Requests(rudytest.Get)[0].Header
	if v := h.Get("A2A-Extensions"); !bytes.Contains([]byte(v), []byte(receiptURI)) || !bytes.Contains([]byte(v), []byte(usageURI)) {
		t.Errorf("A2A-Extensions %q", v)
	}
}
