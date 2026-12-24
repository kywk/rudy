// RU-28：C6「A2A 協定訊息的 JSON 巢狀超過 10000 層時立即停止解析並回報 InvalidResponse」。
// 層數以整個協定訊息計算。量測配置量的案例不平行執行。
package agent_test

import (
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/kywk/rudy"
)

// v020Nest 在 doc 的結尾大括號前加入 metadata，使整份文件最深恰好 depth 層。
// used 是 metadata 的值之外已有的層數。
func v020Nest(doc string, used, depth int, objects bool) string {
	open, shut, core := "[", "]", ""
	if objects {
		open, shut, core = `{"a":`, "}", "1"
	}
	n := depth - used
	return doc + `,"metadata":{"d":` + strings.Repeat(open, n) + core + strings.Repeat(shut, n) + `}`
}

// v020DeepTask 回傳送件或查件的深層回覆內容。
func v020DeepTask(c *call, depth int, objects, wrapped bool) []byte {
	used := 2 // 任務物件與 metadata 物件。
	if wrapped {
		used++
	}
	if c.rpc {
		used++
	}
	task := taskJSON(taskID, "TASK_STATE_COMPLETED")
	task = v020Nest(task[:len(task)-1], used, depth, objects) + "}"
	if wrapped {
		task = `{"task":` + task + `}`
	}
	return c.v020Envelope(task)
}

func v020Depth(raw []byte) int {
	depth, deepest := 0, 0
	for _, b := range raw {
		switch b {
		case '{', '[':
			depth++
			deepest = max(deepest, depth)
		case '}', ']':
			depth--
		}
	}
	return deepest
}

func TestV020Depth(t *testing.T) {
	for _, b := range bindings {
		for _, objects := range []bool{false, true} {
			for _, tc := range []struct {
				depth int
				ok    bool
			}{{10000, true}, {10001, false}, {100000, false}} {
				name := b.name + map[bool]string{true: "/物件/", false: "/陣列/"}[objects] + strconv.Itoa(tc.depth)
				t.Run(name+"/送件", func(t *testing.T) {
					f := newFake(t, b)
					f.on(func(c *call) {
						body := v020DeepTask(c, tc.depth, objects, true)
						if got := v020Depth(body); got != tc.depth {
							t.Errorf("測資層數 %d，應為 %d", got, tc.depth)
						}
						writeJSON(c.w, 200, body)
					})
					res, err := newClient(t, f.source()).Send(v020Context(t), newRequest())
					if tc.ok && err != nil {
						t.Errorf("%v", err)
					}
					if !tc.ok {
						assertKinds(t, err, rudy.InvalidResponse, rudy.UnknownOutcome)
						assertStatus(t, res.Status, rudy.StatusUnknown)
					}
					f.assertCounts(t, 0, 1, 0, 0)
				})
				t.Run(name+"/查件", func(t *testing.T) {
					f := newFake(t, b)
					client := newClient(t, f.source())
					sent, err := client.Send(v020Context(t), newRequest())
					if err != nil || sent.Task == nil {
						t.Fatalf("%v", err)
					}
					f.on(func(c *call) { writeJSON(c.w, 200, v020DeepTask(c, tc.depth, objects, false)) })
					_, err = client.Get(v020Context(t), *sent.Task)
					if tc.ok && err != nil {
						t.Errorf("%v", err)
					}
					if !tc.ok {
						assertKinds(t, err, rudy.InvalidResponse)
					}
					if n := len(f.ops(opGet)); n != 1 {
						t.Errorf("查件 %d 次", n)
					}
				})
				t.Run(name+"/串流", func(t *testing.T) {
					f := newStreamFake(t, b, func(c *call) { c.stream().send(deepEvent(c, tc.depth, objects)) })
					_, err := newClient(t, f.source()).Stream(v020Context(t), newRequest(), rudy.RunOptions{})
					if tc.ok && err != nil {
						t.Errorf("%v", err)
					}
					if !tc.ok {
						assertKinds(t, err, rudy.InvalidResponse, rudy.UnknownOutcome)
					}
					f.assertStreamCounts(t, 1, 1, 0)
				})
			}
		}
	}
}

// deepEvent 是串流事件本體，封套由 sse.send 加上。
func deepEvent(c *call, depth int, objects bool) string {
	used := 3 // {"task":{"metadata":{…
	if c.rpc {
		used++
	}
	task := taskJSON(taskID, "TASK_STATE_COMPLETED")
	return `{"task":` + v020Nest(task[:len(task)-1], used, depth, objects) + "}}"
}

func TestV020DepthCard(t *testing.T) {
	for _, tc := range []struct {
		depth int
		ok    bool
	}{{10000, true}, {10001, false}} {
		t.Run(strconv.Itoa(tc.depth), func(t *testing.T) {
			f := newFake(t, httpJSON)
			card := marshal(f.cardDoc())
			raw := []byte(string(card[:len(card)-1]) + `,"x_synthetic":` +
				strings.Repeat("[", tc.depth-1) + strings.Repeat("]", tc.depth-1) + "}")
			if got := v020Depth(raw); got != tc.depth {
				t.Fatalf("測資層數 %d", got)
			}
			f.setCard(raw)
			source := f.source()
			source.CardTrust.URL = f.cardURL()
			res, err := newClient(t, source).Send(v020Context(t), newRequest())
			sends := 0
			if tc.ok {
				sends = 1
				if err != nil {
					t.Errorf("%v", err)
				}
			} else {
				assertKinds(t, err, rudy.InvalidResponse)
				assertStatus(t, res.Status, rudy.StatusNotSent)
			}
			f.assertCounts(t, 1, sends, 0, 0)
		})
	}
}

// 字串內的括號與大量同層陣列不算巢狀。
func TestV020DepthNotCounted(t *testing.T) {
	for _, b := range bindings {
		t.Run(b.name, func(t *testing.T) {
			f := newFake(t, b)
			f.on(func(c *call) {
				task := taskJSON(taskID, "TASK_STATE_COMPLETED")
				c.ok(`{"task":` + task[:len(task)-1] + `,"metadata":{"s":"\"` + strings.Repeat("[{", 20000) +
					`\\","w":[` + strings.Repeat("[],{},", 20000) + `1]}}}`)
			})
			if _, err := newClient(t, f.source()).Send(v020Context(t), newRequest()); err != nil {
				t.Errorf("%v", err)
			}
			f.assertCounts(t, 0, 1, 0, 0)
		})
	}
}

// 8 MiB 的開括號不得造成數百 MB 的配置。量測含本機伺服器與讀取本文的配置。
func TestV020DepthAllocation(t *testing.T) {
	payload := []byte(`{"task":{"metadata":{"d":` + strings.Repeat("[", 8<<20))
	for _, b := range bindings {
		t.Run(b.name, func(t *testing.T) {
			f := newFake(t, b)
			f.on(func(c *call) {
				body := payload
				if c.rpc {
					body = append([]byte(`{"jsonrpc":"2.0","id":`+string(c.rpcID)+`,"result":`), payload...)
				}
				writeJSON(c.w, 200, body)
			})
			client := newClient(t, f.source())
			runtime.GC()
			var before, after runtime.MemStats
			runtime.ReadMemStats(&before)
			_, err := client.Send(v020Context(t), newRequest())
			runtime.ReadMemStats(&after)
			assertKinds(t, err, rudy.InvalidResponse, rudy.UnknownOutcome)
			total := (after.TotalAlloc - before.TotalAlloc) >> 20
			t.Logf("配置 %d MiB", total)
			if total > 128 {
				t.Errorf("配置 %d MiB，超過 128 MiB", total)
			}
			f.assertCounts(t, 0, 1, 0, 0)
		})
	}
}
