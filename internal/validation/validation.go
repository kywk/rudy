// Package validation 以 JSON Schema 驗證資料。不連線、不讀取檔案，也不引用根套件。
package validation

import (
	"bytes"
	"encoding/json"
	"errors"
	"strconv"
	"strings"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

// 錯誤不附細節，避免帶出 Schema、資料或欄位路徑。
var (
	ErrSchema   = errors.New("schema cannot be compiled")
	ErrInvalid  = errors.New("data is not valid JSON")
	ErrMismatch = errors.New("data does not match schema")
)

// location 是文件的基底位址，須為階層式，相對參照才不會被視為文件本身。
const location = "rudy://schema/document"

// Schema 可並行使用。
type Schema struct{ compiled *jsonschema.Schema }

// Object 編譯必須為 JSON 物件的 Schema。
func Object(raw []byte) (*Schema, error) {
	if !bytes.HasPrefix(bytes.TrimLeft(raw, " \t\r\n"), []byte("{")) {
		return nil, ErrSchema
	}
	return Compile(raw)
}

// Compile 編譯 Schema，可為物件或布林值。沒有 $schema 時採 Draft 2020-12。
func Compile(raw []byte) (_ *Schema, err error) {
	defer recovered(&err, ErrSchema)
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil || vocabulary(doc) || !bounded(doc) {
		return nil, ErrSchema
	}
	compiler := jsonschema.NewCompiler()
	compiler.DefaultDraft(jsonschema.Draft2020)
	// 預設會讀取本機檔案，移除後只能參照文件本身與套件內建的標準 Schema。
	compiler.UseLoader(nil)
	if compiler.AddResource(location, doc) != nil {
		return nil, ErrSchema
	}
	compiled, err := compiler.Compile(location)
	if err != nil {
		return nil, ErrSchema
	}
	return &Schema{compiled}, nil
}

// Check 驗證一份 JSON，數值保留原精度。
func (s *Schema) Check(data []byte) (err error) {
	value, err := jsonschema.UnmarshalJSON(bytes.NewReader(data))
	if err != nil {
		return ErrInvalid
	}
	if !bounded(value) {
		return ErrMismatch
	}
	defer recovered(&err, ErrMismatch)
	if s.compiled.Validate(value) != nil {
		return ErrMismatch
	}
	return nil
}

// recovered 是最後防線，不可讓來源的內容使套件 panic 而中斷程序。
func recovered(err *error, as error) {
	if recover() != nil {
		*err = as
	}
}

// vocabulary 辨識以單一詞彙作為 $schema 的文件。套件會接受，但略過其他關鍵字而誤判為符合。
func vocabulary(doc any) bool {
	fields, _ := doc.(map[string]any)
	dialect, _ := fields["$schema"].(string)
	return strings.Contains(dialect, "/meta/")
}

// maxExponent 限制數值的指數。套件以精確分數運算，過大的指數會展開成巨大的整數，
// 更大時則無法解析，使上下限失效。
const maxExponent = 4096

// bounded 核對整份內容的數值都在可處理的範圍內。
func bounded(value any) bool {
	switch value := value.(type) {
	case json.Number:
		i := strings.IndexAny(value.String(), "eE")
		if i < 0 {
			return true
		}
		exponent, err := strconv.Atoi(value.String()[i+1:])
		return err == nil && -maxExponent <= exponent && exponent <= maxExponent
	case []any:
		for _, item := range value {
			if !bounded(item) {
				return false
			}
		}
	case map[string]any:
		for _, item := range value {
			if !bounded(item) {
				return false
			}
		}
	}
	return true
}
