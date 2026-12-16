package permission

import (
	"net/netip"
	"strings"
)

// CanonicalHost 让 URL 校验、黑白名单和审计使用相同的主机身份。
// 只接受 ASCII DNS 标签（国际域名用 punycode），避免传输层二次转换。
func CanonicalHost(raw string) (string, bool) {
	host := strings.TrimSuffix(raw, ".")
	if ip, err := netip.ParseAddr(host); err == nil && ip.Zone() == "" {
		return ip.Unmap().String(), true
	}
	if len(host) > 253 {
		return "", false
	}
	numeric := true
	for label := range strings.SplitSeq(host, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return "", false
		}
		for _, r := range label {
			if r >= '0' && r <= '9' {
				continue
			}
			if !(r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' || r == '-') {
				return "", false
			}
			numeric = false
		}
	}
	if numeric {
		return "", false
	}
	return strings.ToLower(host), true
}

func ValidHostRule(rule string) bool {
	raw, wild := strings.CutPrefix(rule, "*.")
	host, ok := CanonicalHost(raw)
	_, err := netip.ParseAddr(host)
	return ok && (!wild || err != nil)
}

func matchesHost(host string, rules []string) bool {
	for _, rule := range rules {
		raw, wild := strings.CutPrefix(rule, "*.")
		pattern, ok := CanonicalHost(raw)
		if ok && ((!wild && host == pattern) || (wild && strings.HasSuffix(host, "."+pattern))) {
			return true
		}
	}
	return false
}

func decideNetwork(rules Rules, raw string) (Decision, string) {
	host, ok := CanonicalHost(raw)
	switch {
	case !ok:
		return Deny, "无效网络主机"
	case matchesHost(host, rules.DenyHosts):
		return Deny, "命中 web_fetch.deny_hosts: " + host
	case matchesHost(host, rules.AllowHosts):
		return Allow, "命中 web_fetch.allow_hosts: " + host
	default:
		return Ask, "网络访问需单次确认: " + host
	}
}
