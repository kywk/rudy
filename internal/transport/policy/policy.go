// Package policy 共用靜態設定與連線時的核准規則，不依賴根套件。
package policy

import (
	"net/netip"
	"net/url"
	"strconv"
	"strings"
)

func Host(h string) bool {
	if ip, err := netip.ParseAddr(h); err == nil {
		return ip.Zone() == ""
	}
	if len(h) > 253 {
		return false
	}
	for _, part := range strings.Split(h, ".") {
		if len(part) == 0 || len(part) > 63 || part[0] == '-' || part[len(part)-1] == '-' {
			return false
		}
		for _, c := range part {
			if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-') {
				return false
			}
		}
	}
	return true
}

func URL(raw string) *url.URL {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" && u.Scheme != "http" || u.User != nil || !Host(u.Hostname()) || strings.ContainsAny(raw, "?#\\") || strings.HasSuffix(u.Host, ":") {
		return nil
	}
	if strings.HasPrefix(u.Host, "[") != strings.Contains(u.Hostname(), ":") {
		return nil
	}
	if p := u.Port(); p != "" {
		if v, e := strconv.ParseUint(p, 10, 16); e != nil || v == 0 {
			return nil
		}
	}
	return u
}

// HTTP 例外綁定設定端點。即使符合例外，解析結果仍須為內網。
func Approved(u *url.URL, exceptions, allow []string) bool {
	if u.Scheme == "http" {
		found := false
		for _, raw := range exceptions {
			v := URL(raw)
			if v != nil && v.Scheme == u.Scheme && strings.EqualFold(v.Host, u.Host) && strings.TrimSuffix(v.EscapedPath(), "/") == strings.TrimSuffix(u.EscapedPath(), "/") {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	h := u.Hostname()
	if strings.EqualFold(h, "localhost") && u.Scheme == "https" {
		return Address(u, netip.MustParseAddr("127.0.0.1"), allow) || Address(u, netip.IPv6Loopback(), allow)
	}
	if ip, err := netip.ParseAddr(h); err == nil {
		return Address(u, ip, allow)
	}
	return true
}

var blocked = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("168.63.129.16/32"), netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"), netip.MustParsePrefix("192.88.99.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"), netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"), netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("fd00:ec2::254/128"), netip.MustParsePrefix("2001::/23"),
	netip.MustParsePrefix("2001:db8::/32"), netip.MustParsePrefix("2002::/16"),
	netip.MustParsePrefix("3fff::/20"),
}

var publicV6 = netip.MustParsePrefix("2000::/3")

func Address(u *url.URL, ip netip.Addr, allow []string) bool {
	ip = ip.Unmap()
	if ip.Zone() != "" || !ip.IsGlobalUnicast() && !ip.IsLoopback() {
		return false
	}
	for _, p := range blocked {
		if p.Contains(ip) {
			return false
		}
	}
	if strings.EqualFold(u.Hostname(), "localhost") && !ip.IsLoopback() {
		return false
	}
	private := ip.IsPrivate() || ip.IsLoopback()
	if !private {
		return u.Scheme == "https" && (ip.Is4() || publicV6.Contains(ip))
	}
	if u.Scheme == "http" {
		return true
	} // Approved 已檢查逐端點授權。
	for _, a := range allow {
		if strings.EqualFold(a, u.Hostname()) {
			return true
		}
		if v, e := netip.ParseAddr(a); e == nil && v.Unmap() == ip {
			return true
		}
		if p, e := netip.ParsePrefix(a); e == nil && p.Contains(ip) {
			return true
		}
	}
	return false
}

func Header(name string, secret bool) bool {
	if name == "" {
		return false
	}
	for _, c := range name {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-') {
			return false
		}
	}
	k := strings.ToLower(name)
	switch k {
	case "host", "cookie", "set-cookie", "connection", "content-length", "transfer-encoding", "trailer", "te", "upgrade", "expect", "keep-alive", "forwarded", "via", "referer", "location", "user-agent", "idempotency-key", "x-idempotency-key":
		return false
	}
	if strings.HasPrefix(k, "proxy-") || strings.HasPrefix(k, "x-forwarded-") {
		return false
	}
	if !secret {
		for _, part := range []string{"auth", "token", "key", "secret", "password", "cookie"} {
			if strings.Contains(k, part) {
				return false
			}
		}
	}
	return true
}

func Value(v string) bool {
	for _, c := range v {
		if c < 32 || c == 127 {
			return false
		}
	}
	return true
}
