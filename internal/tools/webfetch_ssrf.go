package tools

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"net/url"
	"strings"
	"syscall"

	"github.com/HeShen-1/minicode/internal/permission"
)

// 只接受公网单播；IsGlobalUnicast 本身未排除私网、文档段和转换地址。
// IPv6 只放行当前公网分配空间，另拒绝其中的协议保留段和隧道前缀。
func publicIP(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.Zone() != "" {
		return false
	}
	if ip.Is6() {
		return netip.MustParsePrefix("2000::/3").Contains(ip) &&
			!netip.MustParsePrefix("2001::/23").Contains(ip) &&
			!netip.MustParsePrefix("2001:db8::/32").Contains(ip) &&
			!netip.MustParsePrefix("2002::/16").Contains(ip) &&
			!netip.MustParsePrefix("3fff::/20").Contains(ip)
	}
	for _, cidr := range []string{"0.0.0.0/8", "100.64.0.0/10", "192.0.0.0/24", "192.0.2.0/24", "192.88.99.0/24", "198.18.0.0/15", "198.51.100.0/24", "203.0.113.0/24", "240.0.0.0/4", "168.63.129.16/32"} {
		if netip.MustParsePrefix(cidr).Contains(ip) {
			return false
		}
	}
	return true
}

type fetchError string

func (e fetchError) Error() string { return string(e) }

const blockedAddress fetchError = "web_fetch: blocked non-public or reserved address"

func validateTarget(u *url.URL) (string, error) {
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", fetchError("web_fetch: only HTTP(S) is supported")
	}
	if u.User != nil {
		return "", fetchError("web_fetch: URL credentials are forbidden")
	}
	port := u.Port()
	if strings.HasSuffix(u.Host, ":") || port != "" && !(u.Scheme == "http" && port == "80" || u.Scheme == "https" && port == "443") {
		return "", fetchError("web_fetch: non-standard port")
	}
	host, ok := permission.CanonicalHost(u.Hostname())
	if !ok || u.Opaque != "" {
		return "", fetchError("web_fetch: invalid host")
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		if !publicIP(ip) {
			return "", blockedAddress
		}
	} else if strings.ContainsAny(u.Host, "[]") {
		return "", fetchError("web_fetch: invalid host")
	}
	for _, suffix := range []string{"localhost", "local", "internal", "metadata.goog", "home.arpa"} {
		if host == suffix || strings.HasSuffix(host, "."+suffix) {
			return "", fetchError("web_fetch: blocked host")
		}
	}
	return host, nil
}

// WebFetchTarget 用于审批、事件和结果来源。查询、片段和凭据不进入预览。
func WebFetchTarget(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return ""
	}
	u.User = nil
	u.RawQuery, u.Fragment, u.RawFragment, u.ForceQuery = "", "", "", false
	return u.String()
}

type fetchDialer struct {
	lookup func(context.Context, string) ([]net.IPAddr, error)
	dial   func(context.Context, string, string) (net.Conn, error)
}

func checkSocketIP(_, address string, _ syscall.RawConn) error {
	target, err := netip.ParseAddrPort(address)
	if err != nil || !publicIP(target.Addr()) {
		return blockedAddress
	}
	return nil
}

func (d fetchDialer) connect(ctx context.Context, network, address string) (net.Conn, error) {
	raw, port, err := net.SplitHostPort(address)
	if err != nil || (port != "80" && port != "443") {
		return nil, blockedAddress
	}
	host, ok := permission.CanonicalHost(raw)
	if !ok {
		return nil, blockedAddress
	}
	ip, err := netip.ParseAddr(host)
	if err != nil {
		// 使用绝对域名，禁止本地搜索域改写获批主机。
		answers, err := d.lookup(ctx, host+".")
		if err != nil || len(answers) == 0 {
			return nil, fetchError("web_fetch: DNS lookup failed")
		}
		for _, a := range answers {
			addr, ok := netip.AddrFromSlice(a.IP)
			if !ok || a.Zone != "" || !publicIP(addr) {
				return nil, blockedAddress
			}
			if !ip.IsValid() {
				ip = addr.Unmap()
			}
		}
	}
	if !publicIP(ip) {
		return nil, blockedAddress
	}
	// 原始域名仅供 HTTP Host 与 TLS 验证，连接阶段不再解析。
	return d.dial(ctx, network, net.JoinHostPort(ip.String(), port))
}

func safeFetchError(err error) error {
	// net/http 报错可能包含原始 URL、Location、响应头或任意对端文本。
	var known fetchError
	if errors.As(err, &known) {
		return known
	}
	return fetchError("web_fetch: HTTP request failed")
}
