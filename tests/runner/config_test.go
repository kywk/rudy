package runner_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/kywk/rudy"
	"github.com/kywk/rudy/rudytest"
)

// A03、A17：同一段業務程式與請求，只換設定即可取得相容結果。
// 設定先以 JSON 往返，Runtime 由程式另行注入，三種憑證解析器皆可。
func TestConfigRoundTrip(t *testing.T) {
	t.Setenv("RUDY_RUNNER_TEST_KEY", "rudytest-credential")
	custom := &resolver{}
	resolvers := []struct {
		name string
		ref  string
		impl rudy.CredentialResolver
	}{
		{"env", "RUDY_RUNNER_TEST_KEY", rudy.EnvResolver{}},
		{"memory", "key", rudy.MemoryResolver{"key": "rudytest-credential"}},
		{"custom", "key", custom},
	}
	for _, kind := range kinds {
		for _, r := range resolvers {
			t.Run(string(kind)+"/"+r.name, func(t *testing.T) {
				m := ready(t, kind)
				saved := m.source
				saved.CredentialRef = r.ref
				raw, err := json.Marshal(saved)
				if err != nil {
					t.Fatal(err)
				}
				if strings.Contains(string(raw), "rudytest-credential") {
					t.Fatalf("設定含明文憑證：%s", raw)
				}
				var loaded rudy.Source
				if err := json.Unmarshal(raw, &loaded); err != nil {
					t.Fatal(err)
				}
				loaded.Runtime.Credentials = r.impl
				res, err := run(t.Context(), loaded, request("config"), rudy.RunOptions{})
				completed(t, res, err)
				receipt := map[rudy.SourceKind]rudy.CheckResult{rudy.SourceModel: unchecked,
					rudy.SourceAgent: check(rudy.Unverified, rudy.ReasonReceiptMissing), rudy.SourceCorgi: verified}[kind]
				wantVerification(t, res.Verification, receipt, verified, receipt)
				if m.works() != 1 {
					t.Errorf("送件 %d 次", m.works())
				}
			})
		}
	}
	if custom.count() == 0 {
		t.Error("未使用自訂解析器")
	}
}

// 依來源種類選用一般或串流操作。
func TestRunOperations(t *testing.T) {
	t.Parallel()
	for _, kind := range kinds {
		for _, mode := range modes {
			t.Run(string(kind)+"/"+mode.name, func(t *testing.T) {
				t.Parallel()
				m := ready(t, kind)
				res, err := run(t.Context(), m.source, request("ops"), mode.opts)
				completed(t, res, err)
				streaming := mode.name == "stream"
				if kind == rudy.SourceModel {
					var sent struct{ Stream bool }
					requests := m.Requests(rudytest.Inference)
					if len(requests) != 1 || json.Unmarshal(requests[0].Body, &sent) != nil || sent.Stream != streaming {
						t.Errorf("推論 %d 次，stream = %v", len(requests), sent.Stream)
					}
					return
				}
				send, stream := 1, 0
				if streaming {
					send, stream = 0, 1
				}
				if m.Count(rudytest.Send) != send || m.Count(rudytest.Stream) != stream || m.Count(rudytest.Subscribe) != 0 {
					t.Errorf("Send %d，Stream %d，Subscribe %d", m.Count(rudytest.Send), m.Count(rudytest.Stream), m.Count(rudytest.Subscribe))
				}
			})
		}
	}
}
