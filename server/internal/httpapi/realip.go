package httpapi

import (
	"fmt"
	"log"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"
)

// TrustedProxies lists the load balancers and reverse proxies whose
// X-Forwarded-For and X-Real-IP headers are believed. A request from any
// other address is taken to come from that address, whatever its headers
// say: a client can write anything into X-Forwarded-For, and believing it
// let one client spread password guesses over unlimited fake addresses.
type TrustedProxies struct {
	nets []netip.Prefix

	warnMu sync.Mutex
	warned map[string]time.Time
}

// DefaultTrustedProxies trusts only this host (a proxy or sidecar on the
// same machine or Pod).
const DefaultTrustedProxies = "127.0.0.0/8,::1/128"

// ParseTrustedProxies reads a comma separated list of addresses and CIDR
// ranges, e.g. "10.0.0.0/8,192.168.1.10". "none" trusts nobody.
func ParseTrustedProxies(s string) (*TrustedProxies, error) {
	t := &TrustedProxies{warned: map[string]time.Time{}}
	s = strings.TrimSpace(s)
	if s == "" || s == "none" {
		return t, nil
	}
	for _, part := range strings.Split(s, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if strings.Contains(part, "/") {
			p, err := netip.ParsePrefix(part)
			if err != nil {
				return nil, fmt.Errorf("trusted proxies: %q is not an address or CIDR range", part)
			}
			t.nets = append(t.nets, p.Masked())
			continue
		}
		a, err := netip.ParseAddr(part)
		if err != nil {
			return nil, fmt.Errorf("trusted proxies: %q is not an address or CIDR range", part)
		}
		t.nets = append(t.nets, netip.PrefixFrom(a.Unmap(), a.Unmap().BitLen()))
	}
	return t, nil
}

func mustTrustedProxies(s string) *TrustedProxies {
	t, err := ParseTrustedProxies(s)
	if err != nil {
		panic(err)
	}
	return t
}

func (t *TrustedProxies) trusted(a netip.Addr) bool {
	a = a.Unmap()
	for _, p := range t.nets {
		if p.Contains(a) {
			return true
		}
	}
	return false
}

// String lists the ranges, for the startup log.
func (t *TrustedProxies) String() string {
	if len(t.nets) == 0 {
		return "none"
	}
	var out []string
	for _, p := range t.nets {
		out = append(out, p.String())
	}
	return strings.Join(out, ",")
}

// ClientAddr is the address a request came from. Forwarding headers count
// only when the peer is a trusted proxy; X-Forwarded-For is then read from
// the right (the entry each trusted proxy appended) and the first entry not
// itself a trusted proxy wins, so whatever the client put in front is
// ignored.
func (t *TrustedProxies) ClientAddr(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	peer, err := netip.ParseAddr(host)
	if err != nil || !t.trusted(peer) {
		if err == nil && (r.Header.Get("X-Forwarded-For") != "" || r.Header.Get("X-Real-IP") != "") {
			t.warnUntrusted(host)
		}
		return host
	}
	var hops []string
	for _, v := range r.Header.Values("X-Forwarded-For") {
		for _, h := range strings.Split(v, ",") {
			if h = strings.TrimSpace(h); h != "" {
				hops = append(hops, h)
			}
		}
	}
	if len(hops) == 0 {
		if ip := strings.TrimSpace(r.Header.Get("X-Real-IP")); ip != "" {
			if a, err := netip.ParseAddr(ip); err == nil {
				return a.Unmap().String()
			}
		}
		return host
	}
	last := host
	for i := len(hops) - 1; i >= 0; i-- {
		a, err := netip.ParseAddr(hops[i])
		if err != nil {
			return last // garbage: stop at the last hop a trusted proxy vouched for
		}
		last = a.Unmap().String()
		if !t.trusted(a) {
			return last
		}
	}
	return last // every hop is a trusted proxy
}

// warnUntrusted logs, at most hourly per address, that forwarding headers
// from a peer are being ignored: behind a proxy that is not listed every
// user shares the proxy's address, so the per-address login limit counts
// them together.
func (t *TrustedProxies) warnUntrusted(peer string) {
	t.warnMu.Lock()
	defer t.warnMu.Unlock()
	if last, ok := t.warned[peer]; ok && time.Since(last) < time.Hour {
		return
	}
	if len(t.warned) > 1000 {
		t.warned = map[string]time.Time{}
	}
	t.warned[peer] = time.Now()
	log.Printf("ignoring X-Forwarded-For / X-Real-IP from %s: not a trusted proxy. If %s is your load balancer, add it to -trusted-proxies (DBOLLO_TRUSTED_PROXIES)", peer, peer)
}
