package core

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"regexp"
	"strings"
	"syscall"
	"time"
)

// Webhook requests are made by the server, so an app owner who could aim
// one at any address could use the server to reach what only it can reach:
// services on its own host, the internal network, a cloud metadata service.
// By default a webhook may only connect to public addresses. Internal
// receivers are allowed with -webhook-allow / DBOLLO_WEBHOOK_ALLOW, a list
// of addresses and CIDR ranges chosen by whoever runs the server.
//
// The check runs on the address actually dialled (after DNS), so a name
// that resolves to a public address when the hook is created and to an
// internal one later (DNS rebinding) is still refused. Redirects are not
// followed.

// egressPolicy decides which addresses webhooks may connect to.
type egressPolicy struct {
	allow []netip.Prefix
}

// always refused unless listed in the allow list; on top of what
// netip.Addr's predicates catch (loopback, private, link-local, multicast,
// unspecified)
var specialRanges = mustPrefixes(
	"0.0.0.0/8",       // "this network"
	"100.64.0.0/10",   // carrier-grade NAT; also Alibaba Cloud's metadata 100.100.100.200
	"192.0.0.0/24",    // IETF protocol assignments
	"192.0.2.0/24",    // documentation
	"198.18.0.0/15",   // benchmarking
	"198.51.100.0/24", // documentation
	"203.0.113.0/24",  // documentation
	"240.0.0.0/4",     // reserved, and broadcast
	"64:ff9b::/96",    // NAT64: would reach an IPv4 address through a translator
	"64:ff9b:1::/48",  // local-use NAT64
	"2001:db8::/32",   // documentation
	"fec0::/10",       // deprecated site-local
)

func mustPrefixes(ss ...string) []netip.Prefix {
	out := make([]netip.Prefix, len(ss))
	for i, s := range ss {
		out[i] = netip.MustParsePrefix(s)
	}
	return out
}

// parseEgress reads the allow list: addresses and CIDR ranges separated by
// commas, "private" for every private, loopback and link-local range at
// once, or "" / "none" for public addresses only.
func parseEgress(s string) (*egressPolicy, error) {
	p := &egressPolicy{}
	for _, part := range strings.Split(s, ",") {
		part = strings.TrimSpace(part)
		switch part {
		case "", "none":
			continue
		case "private":
			p.allow = append(p.allow, mustPrefixes("10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "127.0.0.0/8",
				"169.254.0.0/16", "100.64.0.0/10", "fc00::/7", "::1/128", "fe80::/10")...)
			continue
		}
		if strings.Contains(part, "/") {
			pf, err := netip.ParsePrefix(part)
			if err != nil {
				return nil, fmt.Errorf("webhook allow list: %q is not an address or CIDR range", part)
			}
			p.allow = append(p.allow, pf.Masked())
			continue
		}
		a, err := netip.ParseAddr(part)
		if err != nil {
			return nil, fmt.Errorf("webhook allow list: %q is not an address or CIDR range", part)
		}
		a = a.Unmap()
		p.allow = append(p.allow, netip.PrefixFrom(a, a.BitLen()))
	}
	return p, nil
}

func (p *egressPolicy) permitted(a netip.Addr) bool {
	a = a.Unmap()
	for _, pf := range p.allow {
		if pf.Contains(a) {
			return true
		}
	}
	if !a.IsGlobalUnicast() || a.IsPrivate() || a.IsLoopback() || a.IsLinkLocalUnicast() {
		return false
	}
	for _, pf := range specialRanges {
		if pf.Contains(a) {
			return false
		}
	}
	return true
}

var odd = regexp.MustCompile(`^(?i:[0-9.]+|0x[0-9a-f.x]+)$`)

// errBlockedAddress is wrapped by every refusal, so callers can tell it
// from a network error.
var errBlockedAddress = errors.New("blocked address")

func blockedErr(host string, a netip.Addr) error {
	what := host
	if host != a.String() {
		what = fmt.Sprintf("%s（解析为 %s）", host, a)
	}
	return fmt.Errorf("%w: %s 是本机、内网或保留地址，Webhook 默认不能访问；如确需投递到内网，请服务端管理员用 -webhook-allow / DBOLLO_WEBHOOK_ALLOW 放行该地址段", errBlockedAddress, what)
}

// checkHost resolves host and refuses it if any of its addresses is not
// permitted. A name that does not resolve now is let through: the dial
// checks it again when a delivery is made.
func (p *egressPolicy) checkHost(ctx context.Context, host string) error {
	host = strings.TrimSuffix(host, ".")
	if a, err := netip.ParseAddr(host); err == nil {
		if !p.permitted(a) {
			return blockedErr(host, a)
		}
		return nil
	}
	if odd.MatchString(host) {
		// 127.1, 2130706433, 0x7f000001: shorthand for addresses that some
		// HTTP clients expand; not a name, and not an address we accept
		return fmt.Errorf("%w: %s 不是标准写法的 IP 地址", errBlockedAddress, host)
	}
	if strings.EqualFold(host, "localhost") || strings.HasSuffix(strings.ToLower(host), ".localhost") {
		return blockedErr(host, netip.MustParseAddr("127.0.0.1"))
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	addrs, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil {
		return nil
	}
	for _, a := range addrs {
		if !p.permitted(a) {
			return blockedErr(host, a)
		}
	}
	return nil
}

// client builds the HTTP client webhooks are posted with: a 5s timeout,
// no redirects, every dial checked against the policy. An HTTP(S)_PROXY
// from the environment is still used; the proxy itself was chosen by
// whoever runs the server, so connecting to it is allowed, and the target
// is checked by name before the request goes to the proxy.
func (p *egressPolicy) client() *http.Client {
	guarded := &net.Dialer{Timeout: 5 * time.Second, Control: func(network, address string, _ syscall.RawConn) error {
		host, _, err := net.SplitHostPort(address)
		if err != nil {
			return err
		}
		a, err := netip.ParseAddr(host)
		if err != nil {
			return fmt.Errorf("%w: %s", errBlockedAddress, address)
		}
		if !p.permitted(a) {
			return blockedErr(host, a)
		}
		return nil
	}}
	plain := &net.Dialer{Timeout: 5 * time.Second}
	proxies := envProxyAddrs()
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.Proxy = func(req *http.Request) (*url.URL, error) {
		u, err := http.ProxyFromEnvironment(req)
		if err != nil || u == nil {
			return u, err
		}
		if err := p.checkHost(req.Context(), req.URL.Hostname()); err != nil {
			return nil, err
		}
		return u, nil
	}
	tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		if proxies[addr] {
			return plain.DialContext(ctx, network, addr)
		}
		return guarded.DialContext(ctx, network, addr)
	}
	return &http.Client{
		Timeout:       5 * time.Second,
		Transport:     tr,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// envProxyAddrs lists the host:port of the proxies in the environment.
func envProxyAddrs() map[string]bool {
	out := map[string]bool{}
	for _, k := range []string{"HTTP_PROXY", "http_proxy", "HTTPS_PROXY", "https_proxy"} {
		v := os.Getenv(k)
		if v == "" {
			continue
		}
		if !strings.Contains(v, "://") {
			v = "http://" + v
		}
		u, err := url.Parse(v)
		if err != nil || u.Host == "" {
			continue
		}
		port := u.Port()
		if port == "" {
			port = map[string]string{"https": "443", "socks5": "1080"}[u.Scheme]
			if port == "" {
				port = "80"
			}
		}
		out[net.JoinHostPort(u.Hostname(), port)] = true
	}
	return out
}
