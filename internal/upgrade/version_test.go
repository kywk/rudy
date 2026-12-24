package upgrade

import "testing"

func TestVersionPattern(t *testing.T) {
	for _, v := range []string{"v0.1.0", "v1.2.3-rc.1", "v0.0.0-20261224010203-abcdefabcdef", "v0.0.0-00010101000000-000000000000"} {
		if !versionPattern.MatchString(v) {
			t.Errorf("應接受 %s", v)
		}
	}
	for _, v := range []string{"latest", "main", "v1", "v0.1", "0.1.0", "v0.1.0-", "v01.0.0", "v0.1.0-01", "v0.1.0+meta", "v0.1.0\n", ">=v0.1.0"} {
		if versionPattern.MatchString(v) {
			t.Errorf("應拒絕 %q", v)
		}
	}
}

func TestCompareVersions(t *testing.T) {
	order := []string{"v0.0.0-20260101000000-abcdefabcdef", "v0.0.9", "v0.0.10", "v1.0.0-1", "v1.0.0-2", "v1.0.0-10",
		"v1.0.0-alpha", "v1.0.0-alpha.1", "v1.0.0-beta", "v1.0.0", "v1.0.1-0.20260101000000-abcdefabcdef", "v1.0.1"}
	for i, a := range order {
		for j, b := range order {
			if got := compareVersions(a, b); got < 0 != (i < j) || got > 0 != (i > j) {
				t.Errorf("compareVersions(%s, %s) = %d", a, b, got)
			}
		}
	}
}
