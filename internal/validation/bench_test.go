package validation

import "testing"

func BenchmarkCompile(b *testing.B) {
	raw := []byte(`{"type":"object","properties":{"summary":{"type":"string"},"items":{"type":"array","items":{"type":"object","properties":{"id":{"type":"integer"},"name":{"type":"string"}},"required":["id"]}}},"required":["summary"]}`)
	b.ReportAllocs()
	for b.Loop() {
		if _, err := Object(raw); err != nil {
			b.Fatal(err)
		}
	}
}
