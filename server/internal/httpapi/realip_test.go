package httpapi

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestClientAddr(t *testing.T) {
	lb := mustTrustedProxies("10.0.0.0/8, 192.168.1.10")
	for _, c := range []struct {
		name, peer, xff, xri, want string
		proxies                    *TrustedProxies
	}{
		{"direct client, headers ignored", "203.0.113.5:4000", "1.1.1.1", "2.2.2.2", "203.0.113.5", lb},
		{"through the LB", "10.1.2.3:80", "203.0.113.5", "", "203.0.113.5", lb},
		{"spoofed entries in front are ignored", "10.1.2.3:80", "6.6.6.6, 7.7.7.7, 203.0.113.5", "", "203.0.113.5", lb},
		{"chain of trusted proxies", "10.1.2.3:80", "6.6.6.6, 203.0.113.5, 192.168.1.10, 10.9.9.9", "", "203.0.113.5", lb},
		{"two header lines", "10.1.2.3:80", "", "", "203.0.113.7", lb},
		{"garbage stops at the last vouched hop", "10.1.2.3:80", "203.0.113.5, not-an-ip", "", "10.1.2.3", lb},
		{"all hops trusted", "10.1.2.3:80", "10.0.0.1, 10.0.0.2", "", "10.0.0.1", lb},
		{"X-Real-IP from a trusted proxy", "10.1.2.3:80", "", "203.0.113.5", "203.0.113.5", lb},
		{"none trusts nobody", "127.0.0.1:80", "203.0.113.5", "", "127.0.0.1", mustTrustedProxies("none")},
		{"default trusts this host", "127.0.0.1:80", "6.6.6.6, 203.0.113.5", "", "203.0.113.5", mustTrustedProxies(DefaultTrustedProxies)},
		{"IPv6 peer", "[2001:db8::1]:80", "203.0.113.5", "", "2001:db8::1", lb},
		{"IPv4-mapped peer", "[::ffff:10.1.2.3]:80", "203.0.113.5", "", "203.0.113.5", lb},
	} {
		r := httptest.NewRequest("GET", "/", nil)
		r.RemoteAddr = c.peer
		if c.xff != "" {
			r.Header.Set("X-Forwarded-For", c.xff)
		}
		if c.name == "two header lines" {
			r.Header.Add("X-Forwarded-For", "6.6.6.6")
			r.Header.Add("X-Forwarded-For", "203.0.113.7")
		}
		if c.xri != "" {
			r.Header.Set("X-Real-IP", c.xri)
		}
		if got := c.proxies.ClientAddr(r); got != c.want {
			t.Errorf("%s: got %s, want %s", c.name, got, c.want)
		}
	}
	if _, err := ParseTrustedProxies("10.0.0.0/33"); err == nil {
		t.Error("bad CIDR accepted")
	}
	if _, err := ParseTrustedProxies("lb.example.com"); err == nil {
		t.Error("host name accepted")
	}
}

// The drill from the review: wrong passwords, each with a different
// X-Forwarded-For, never hit the per-address limit before the fix.
func TestLoginLimitNotBypassedByForwardedFor(t *testing.T) {
	for _, c := range []struct {
		name    string
		trusted string
		xff     func(i int) string
	}{
		// a client talking to the replica directly
		{"direct", "none", func(i int) string { return fmt.Sprintf("198.51.100.%d", i) }},
		// through a proxy on this host that appends the real address
		// (nginx $proxy_add_x_forwarded_for), the client faking the rest
		{"behind proxy", DefaultTrustedProxies, func(i int) string { return fmt.Sprintf("198.51.100.%d, 203.0.113.9", i) }},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := setup(t)
			e.h.Proxies = mustTrustedProxies(c.trusted)
			limited := 0
			for i := 0; i < loginIPMaxFailures+5; i++ {
				// a different user each time: password spraying, so the
				// per-account lock does not kick in
				body := fmt.Sprintf(`{"username":"user%d","password":"wrong"}`, i)
				req, _ := http.NewRequest("POST", e.srv.URL+"/api/login", stringsReader(body))
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("X-Forwarded-For", c.xff(i))
				resp, err := http.DefaultClient.Do(req)
				if err != nil {
					t.Fatal(err)
				}
				resp.Body.Close()
				if resp.StatusCode == http.StatusTooManyRequests {
					limited++
				}
			}
			if limited != 5 {
				t.Fatalf("%d of %d attempts limited, want the 5 after the first %d", limited, loginIPMaxFailures+5, loginIPMaxFailures)
			}
		})
	}
}

func TestLoginRateBucket(t *testing.T) {
	var l loginLimiter
	now := time.Now()
	n := 0
	for l.allow(now) {
		n++
	}
	if n != int(loginBurst) {
		t.Fatalf("burst %d, want %d", n, int(loginBurst))
	}
	if !l.allow(now.Add(time.Second / time.Duration(loginRate))) {
		t.Fatal("no token after refill time")
	}
	if l.allow(now.Add(time.Second / time.Duration(loginRate))) {
		t.Fatal("refilled more than one token")
	}
}

func stringsReader(s string) *strings.Reader { return strings.NewReader(s) }
