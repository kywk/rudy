// Package api_test 比對公開介面與保存格式。清單見 api.txt，JSON 樣本見 testdata。
package api_test

import (
	"bytes"
	"flag"
	"fmt"
	"go/importer"
	"go/token"
	"go/types"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
)

const (
	module = "github.com/kywk/rudy"
	list   = "api.txt"
	header = `# Rudy v1.0.0-rc.1 的公開介面清單，由 tests/api 產生，請勿手動修改。
# 介面調整經核准後，在儲存庫根目錄以下列命令更新，並逐行檢查差異：
#   go test ./tests/api -run TestAPI -update
`
)

var update = flag.Bool("update", false, "以目前的公開介面更新 api.txt")

// 公開介面須與已提交的清單相同。只比對內容，不判斷差異是否相容。
func TestAPI(t *testing.T) {
	got := surface(t)
	if *update {
		if err := os.WriteFile(list, []byte(header+strings.Join(got, "\n")+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	raw, err := os.ReadFile(list)
	if err != nil {
		t.Fatal(err)
	}
	want := slices.DeleteFunc(strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n"), func(line string) bool {
		return line == "" || strings.HasPrefix(line, "#")
	})
	if diff := compare(want, got); len(diff) != 0 {
		t.Errorf("公開介面與 %s 不同，更新方式見檔案開頭：\n%s", list, strings.Join(diff, "\n"))
	}
}

// compare 列出移除（-）與新增（+）的項目。
func compare(want, got []string) []string {
	var diff []string
	for _, line := range want {
		if !slices.Contains(got, line) {
			diff = append(diff, "- "+line)
		}
	}
	for _, line := range got {
		if !slices.Contains(want, line) {
			diff = append(diff, "+ "+line)
		}
	}
	return diff
}

func TestCompare(t *testing.T) {
	if diff := compare([]string{"a", "b"}, []string{"b", "c"}); !slices.Equal(diff, []string{"- a", "+ c"}) {
		t.Fatal(diff)
	}
}

// surface 由編譯後的匯出資料列出公開介面，一行一項並固定排序。
func surface(t *testing.T) []string {
	t.Helper()
	var paths []string
	for _, line := range golist(t, "-f", "{{.Name}} {{.ImportPath}}", module+"/...") {
		name, path, _ := strings.Cut(line, " ")
		if inner := strings.TrimPrefix(path, module) + "/"; name != "main" && !strings.Contains(inner, "/internal/") &&
			!strings.HasPrefix(inner, "/examples/") && !strings.HasPrefix(inner, "/tests/") {
			paths = append(paths, path)
		}
	}
	if len(paths) == 0 {
		t.Fatal("沒有公開套件")
	}
	files := map[string]string{}
	for _, line := range golist(t, append([]string{"-export", "-deps", "-f", "{{.ImportPath}} {{.Export}}"}, paths...)...) {
		path, file, _ := strings.Cut(line, " ")
		files[path] = file
	}
	exports := importer.ForCompiler(token.NewFileSet(), "gc", func(path string) (io.ReadCloser, error) { return os.Open(files[path]) })
	var lines []string
	for _, path := range paths {
		pkg, err := exports.Import(path)
		if err != nil {
			t.Fatal(err)
		}
		p := printer{pkg: pkg}
		for _, name := range pkg.Scope().Names() {
			if object := pkg.Scope().Lookup(name); object.Exported() {
				p.object(object)
			}
		}
		lines = append(lines, p.lines...)
	}
	slices.Sort(lines)
	return lines
}

// golist 使用執行測試的 go 命令，匯出資料的格式才會相符。相依套件須已下載。
func golist(t *testing.T, args ...string) []string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "go", append([]string{"list"}, args...)...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("go list：%v\n%s", err, stderr.String())
	}
	return strings.Split(strings.TrimSpace(string(out)), "\n")
}

// printer 列出單一套件的介面，本套件的型別不加路徑。
type printer struct {
	pkg   *types.Package
	lines []string
}

func (p *printer) add(format string, args ...any) {
	p.lines = append(p.lines, "pkg "+p.pkg.Path()+", "+fmt.Sprintf(format, args...))
}

func (p *printer) text(t types.Type) string {
	return types.TypeString(t, func(other *types.Package) string {
		if other == p.pkg {
			return ""
		}
		return other.Path()
	})
}

func (p *printer) signature(f *types.Func) string {
	return f.Name() + strings.TrimPrefix(p.text(f.Type()), "func")
}

func (p *printer) object(object types.Object) {
	name := object.Name()
	switch o := object.(type) {
	case *types.Const:
		p.add("const %s %s = %s", name, p.text(o.Type()), o.Val().ExactString())
	case *types.Var:
		p.add("var %s %s", name, p.text(o.Type()))
	case *types.Func:
		p.add("func %s", p.signature(o))
	case *types.TypeName:
		if named, ok := o.Type().(*types.Named); ok && !o.IsAlias() {
			p.named(name, named)
		} else {
			p.add("type %s = %s", name, p.text(types.Unalias(o.Type())))
		}
	}
}

func (p *printer) named(name string, t *types.Named) {
	var params []string
	for param := range t.TypeParams().TypeParams() {
		params = append(params, param.Obj().Name()+" "+p.text(param.Constraint()))
	}
	full := name
	if len(params) != 0 {
		full += "[" + strings.Join(params, ", ") + "]"
	}
	switch u := t.Underlying().(type) {
	case *types.Struct:
		p.add("type %s struct (comparable=%v)", full, types.Comparable(t))
		hidden := false
		for i := range u.NumFields() {
			field, kind, tag := u.Field(i), "field", ""
			if !field.Exported() {
				hidden = true
				continue
			}
			if field.Embedded() {
				kind = "embedded"
			}
			if u.Tag(i) != "" {
				tag = " `" + u.Tag(i) + "`"
			}
			p.add("type %s struct, %s %s %s%s", name, kind, field.Name(), p.text(field.Type()), tag)
		}
		if hidden {
			p.add("type %s struct, unexported fields", name)
		}
	case *types.Interface:
		p.add("type %s interface", full)
		for method := range u.Methods() {
			p.add("type %s interface, method %s", name, p.signature(method))
		}
	default:
		p.add("type %s %s", full, p.text(u))
	}
	// 方法集合含嵌入型別提供的方法。
	values := types.NewMethodSet(t)
	if types.IsInterface(t) {
		return
	}
	for selection := range types.NewMethodSet(types.NewPointer(t)).Methods() {
		method := selection.Obj().(*types.Func)
		if !method.Exported() {
			continue
		}
		receiver := name
		if values.Lookup(method.Pkg(), method.Name()) == nil {
			receiver = "*" + name
		}
		p.add("method (%s) %s", receiver, p.signature(method))
	}
}
