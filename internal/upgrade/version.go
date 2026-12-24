package upgrade

import (
	"cmp"
	"regexp"
	"strings"
)

var versionPattern = func() *regexp.Regexp {
	num := `(0|[1-9][0-9]*)`
	id := `(?:0|[1-9][0-9]*|[0-9]*[A-Za-z-][0-9A-Za-z-]*)`
	return regexp.MustCompile(`^v` + num + `\.` + num + `\.` + num + `(?:-(` + id + `(?:\.` + id + `)*))?$`)
}()

// compareVersions 依語意化版本比較。兩者都須符合 versionPattern，+incompatible 等後綴不影響順序。
func compareVersions(a, b string) int {
	a, _, _ = strings.Cut(a, "+")
	b, _, _ = strings.Cut(b, "+")
	x, y := versionPattern.FindStringSubmatch(a), versionPattern.FindStringSubmatch(b)
	if x == nil || y == nil {
		return strings.Compare(a, b)
	}
	for i := 1; i <= 3; i++ {
		if c := compareNumbers(x[i], y[i]); c != 0 {
			return c
		}
	}
	switch {
	case x[4] == y[4]:
		return 0
	case x[4] == "":
		return 1
	case y[4] == "":
		return -1
	}
	p, q := strings.Split(x[4], "."), strings.Split(y[4], ".")
	for i := 0; i < len(p) && i < len(q); i++ {
		pn, qn := isNumber(p[i]), isNumber(q[i])
		var c int
		switch {
		case pn && qn:
			c = compareNumbers(p[i], q[i])
		case pn:
			c = -1
		case qn:
			c = 1
		default:
			c = strings.Compare(p[i], q[i])
		}
		if c != 0 {
			return c
		}
	}
	return cmp.Compare(len(p), len(q))
}

func isNumber(s string) bool { return strings.Trim(s, "0123456789") == "" }

// compareNumbers 比較沒有前導零的十進位字串，不受整數範圍限制。
func compareNumbers(a, b string) int {
	return cmp.Or(cmp.Compare(len(a), len(b)), strings.Compare(a, b))
}
