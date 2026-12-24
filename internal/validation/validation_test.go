package validation

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func TestCompile(t *testing.T) {
	const draft = `{"$schema":"https://json-schema.org/draft/2020-12/schema",`
	for schema, ok := range map[string]bool{
		`{}`:   true,
		`true`: true,
		` {"$ref":"#/$defs/a","$defs":{"a":{"type":"string"}}}`:                                  true,
		`{"$id":"https://example.com/a","$ref":"b","$defs":{"b":{"$id":"b"}}}`:                   true,
		`{"$dynamicRef":"#n","$defs":{"n":{"$dynamicAnchor":"n","items":{"$dynamicRef":"#n"}}}}`: true,
		`{"properties":{"$ref":{"const":{"$ref":"https://json-schema.org/schema"}}}}`:            true,
		draft + `"type":"object"}`: true,
		`{"$schema":"http://json-schema.org/draft-04/schema#","minimum":1,"exclusiveMinimum":true}`: true,
		``: false, `null`: false, `1`: false, `{} {}`: false,
		`{"type":"none"}`:                     false,
		`{"$ref":"#/$defs/a"}`:                false,
		`{"$ref":"other.json"}`:               false,
		`{"$ref":"file:///etc/hosts"}`:        false,
		`{"$ref":"https://example.com/a"}`:    false,
		`{"$schema":"https://example.com/a"}`: false,
		`{"items":{"$ref":"https://json-schema.org/draft/2020-12/schema"}}`:             true,
		`{"$dynamicRef":"https://json-schema.org/draft/2020-12/schema#meta"}`:           true,
		`{"$schema":"https://json-schema.org/draft/2020-12/meta/core","type":"object"}`: false,
		`{"multipleOf":1e9999999}`:                  false,
		`{"minimum":1e9999999}`:                     false,
		`{"properties":{"a":{"maximum":-1E+4097}}}`: false,
		`{"minimum":1e-4096,"maximum":1e4096}`:      true,
	} {
		if _, err := Compile([]byte(schema)); (err == nil) != ok || err != nil && !errors.Is(err, ErrSchema) {
			t.Errorf("%s: %v", schema, err)
		}
	}
	if _, err := Object([]byte(`true`)); !errors.Is(err, ErrSchema) {
		t.Error(err)
	}
}

func TestCheck(t *testing.T) {
	for _, test := range []struct {
		schema, data string
		want         error
	}{
		{`{"const":9007199254740993}`, `9007199254740993`, nil},
		{`{"const":9007199254740993}`, `9007199254740992`, ErrMismatch},
		{`{"format":"email"}`, `"x"`, nil},
		{`{"$schema":"http://json-schema.org/draft-07/schema#","format":"email"}`, `"x"`, ErrMismatch},
		{`{}`, `{} {}`, ErrInvalid},
		{`{}`, ``, ErrInvalid},
		{`{"$ref":"https://json-schema.org/draft/2020-12/schema"}`, `{"type":"string"}`, nil},
		{`{"$ref":"https://json-schema.org/draft/2020-12/schema"}`, `{"type":"none"}`, ErrMismatch},
		{`{"minimum":1}`, `1e4096`, nil},
		{`{}`, `{"a":[1e4097]}`, ErrMismatch},
		{`{}`, `1e-4097`, ErrMismatch},
		{`{}`, `1e99999999999999999999`, ErrMismatch},
	} {
		schema, err := Compile([]byte(test.schema))
		if err != nil {
			t.Fatal(err)
		}
		if err := schema.Check([]byte(test.data)); err != test.want {
			t.Errorf("%s %s: %v", test.schema, test.data, err)
		}
	}
}

// 大量指數過大的數值不可耗盡 CPU 或使套件 panic。
func TestCheckExponents(t *testing.T) {
	schema, err := Compile([]byte(`{"uniqueItems":true,"items":{"type":"integer","minimum":1,"multipleOf":3}}`))
	if err != nil {
		t.Fatal(err)
	}
	for _, number := range []string{`1e999999,`, `1e9999999,`} {
		start := time.Now()
		if err := schema.Check([]byte(`[` + strings.Repeat(number, 10000) + `1]`)); err != ErrMismatch {
			t.Errorf("%s %v", number, err)
		}
		if elapsed := time.Since(start); elapsed > time.Second {
			t.Errorf("%s %v", number, elapsed)
		}
	}
}
