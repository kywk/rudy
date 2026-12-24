// RU-28：C1 設定值、C2～C4 公開介面的黑箱驗收。以反射與語法樹檢查，改版前後都能編譯。
package candidate_test

import (
	"context"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"math"
	"net/http"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/kywk/rudy"
	"github.com/kywk/rudy/runner"
)

func TestV020RemoteDeadlineRemoved(t *testing.T) {
	if _, ok := reflect.TypeFor[rudy.RunOptions]().FieldByName("RemoteDeadline"); ok {
		t.Error("RunOptions.RemoteDeadline 應移除")
	}
}

func TestV020TransportType(t *testing.T) {
	field, _ := reflect.TypeFor[rudy.Runtime]().FieldByName("Transport")
	if field.Type != reflect.TypeFor[*http.Transport]() {
		t.Errorf("Runtime.Transport 型別為 %v", field.Type)
	}
}

// nil（含具型別的 nil 指標）使用預設傳輸，非 nil 作為範本。
func TestV020TransportUse(t *testing.T) {
	for _, protocol := range protocols {
		t.Run(protocol, func(t *testing.T) {
			for _, transport := range []*http.Transport{nil, {MaxResponseHeaderBytes: 1 << 20}} {
				e := newEnv(t, protocol) // 模擬回覆只排定一次，每次另建環境。
				field := reflect.ValueOf(&e.source.Runtime).Elem().FieldByName("Transport")
				field.Set(reflect.ValueOf(transport))
				if field.Kind() == reflect.Interface && transport == nil {
					field.SetZero()
				}
				if res, err := e.run(t); err != nil || res.Status != rudy.StatusCompleted {
					t.Errorf("transport=%v：%q, %v", transport != nil, res.Status, err)
				}
			}
		})
	}
}

func TestV020CorgiReasonsRemoved(t *testing.T) {
	files, err := filepath.Glob("../../corgi/*.go")
	if err != nil || len(files) == 0 {
		t.Fatalf("找不到 corgi 原始檔：%v", err)
	}
	fset := token.NewFileSet()
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, decl := range file.Decls {
			if gen, ok := decl.(*ast.GenDecl); ok && gen.Tok != token.IMPORT {
				for _, spec := range gen.Specs {
					if value, ok := spec.(*ast.ValueSpec); ok {
						for _, id := range value.Names {
							if id.IsExported() && strings.HasPrefix(id.Name, "Reason") {
								t.Errorf("corgi.%s 應移除", id.Name)
							}
						}
					}
				}
			}
		}
	}
	// 根套件的同名常數保留且值不變。
	got := []string{rudy.ReasonReceiptMissing, rudy.ReasonReceiptInvalid, rudy.ReasonReceiptPartial, rudy.ReasonReceiptDisabled, rudy.ReasonKeysUnavailable}
	want := []string{"receipt_missing", "invalid_receipt", "receipt_partial", "receipt_disabled", "receipt_keys_unavailable"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%q", got)
	}
}

// -1 有效；其他負數經 Run 一律是 InvalidConfig、not_sent、零請求。
func TestV020LimitSetting(t *testing.T) {
	for _, protocol := range protocols {
		t.Run(protocol, func(t *testing.T) {
			e := newEnv(t, protocol)
			requests := 0
			e.hook = func(http.ResponseWriter, *http.Request) bool { requests++; return false }
			for _, limit := range []int64{-2, math.MinInt64} {
				e.source.Network.MaxResponseBytes = limit
				res, err := e.run(t)
				if !errors.Is(err, rudy.InvalidConfig) || res.Status != rudy.StatusNotSent || requests != 0 {
					t.Errorf("%d：%q, %v，請求 %d 次", limit, res.Status, err, requests)
				}
			}
			e.source.Network.MaxResponseBytes = -1
			if err := e.source.Validate(); err != nil {
				t.Errorf("-1：%v", err)
			}
			for _, opts := range []rudy.RunOptions{{}, {OnEvent: func(context.Context, rudy.Event) error { return nil }}} {
				res, err := runner.Runner{}.Run(t.Context(), e.source, rudy.Request{RequestID: "r-v020", MessageID: "m-v020-" + map[bool]string{true: "s", false: "u"}[opts.OnEvent != nil], Input: rudy.Input{Text: "合成輸入"}}, opts)
				if err != nil && !errors.Is(err, rudy.UnsupportedCapability) {
					t.Errorf("-1：%q, %v", res.Status, err)
				}
			}
		})
	}
}
