// Package validation 以 JSON Schema 驗證資料。不連線、不讀取檔案，也不引用根套件。
package validation

import (
	"bytes"
	"errors"
	"reflect"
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
	if err != nil || vocabulary(doc) {
		return nil, ErrSchema
	}
	compiler := jsonschema.NewCompiler()
	compiler.DefaultDraft(jsonschema.Draft2020)
	// 預設會讀取本機檔案，移除後外部參照一律失敗。
	compiler.UseLoader(nil)
	if compiler.AddResource(location, doc) != nil {
		return nil, ErrSchema
	}
	compiled, err := compiler.Compile(location)
	if err != nil || !contained(reflect.ValueOf(compiled), make(map[*jsonschema.Schema]bool)) {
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
	defer recovered(&err, ErrMismatch)
	if s.compiled.Validate(value) != nil {
		return ErrMismatch
	}
	return nil
}

// recovered 處理套件的 panic。指數過大的數值無法比較，不可讓來源的內容中斷程序。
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

var schemaType = reflect.TypeFor[*jsonschema.Schema]()

// contained 核對所有參照都在同一份文件內。套件內建的標準 Schema 不經載入器，須另外排除。
func contained(v reflect.Value, seen map[*jsonschema.Schema]bool) bool {
	switch v.Kind() {
	case reflect.Interface:
		return v.IsNil() || contained(v.Elem(), seen)
	case reflect.Pointer:
		if v.IsNil() {
			return true
		}
		if v.Type() == schemaType {
			schema := v.Interface().(*jsonschema.Schema)
			if seen[schema] {
				return true
			}
			seen[schema] = true
			if !strings.HasPrefix(schema.Location, location+"#") {
				return false
			}
		} else if v.Type() != reflect.TypeFor[*jsonschema.DynamicRef]() {
			return true
		}
		for i := range v.Elem().NumField() {
			if v.Elem().Type().Field(i).IsExported() && !contained(v.Elem().Field(i), seen) {
				return false
			}
		}
	case reflect.Slice:
		for i := range v.Len() {
			if !contained(v.Index(i), seen) {
				return false
			}
		}
	case reflect.Map:
		for _, key := range v.MapKeys() {
			if !contained(v.MapIndex(key), seen) {
				return false
			}
		}
	}
	return true
}
