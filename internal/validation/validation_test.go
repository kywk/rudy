package validation

import (
	"errors"
	"strings"
	"testing"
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
		`{"items":{"$ref":"https://json-schema.org/draft/2020-12/schema"}}`:             false,
		`{"$dynamicRef":"https://json-schema.org/draft/2020-12/schema#meta"}`:           false,
		`{"$schema":"https://json-schema.org/draft/2020-12/meta/core","type":"object"}`: false,
		`{"multipleOf":1e9999999}`: false,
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
		// 套件無法處理過大的指數，須視為不符而非中斷程序。
		{`{"minimum":1}`, `1e9999999`, ErrMismatch},
		{`{"uniqueItems":true}`, `[` + strings.Repeat(`1e9999999,`, 25) + `1]`, ErrMismatch},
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
