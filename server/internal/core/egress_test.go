package core

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/Chenfyuan/dbollo/server/internal/testdb"
)

func TestEgressPolicy(t *testing.T) {
	def, _ := parseEgress("")
	for _, a := range []string{"127.0.0.1", "10.1.2.3", "172.16.0.1", "192.168.1.1", "169.254.169.254", "100.100.100.200",
		"0.0.0.0", "255.255.255.255", "224.0.0.1", "::1", "fe80::1", "fd00::1", "::ffff:127.0.0.1", "::ffff:10.0.0.1",
		"64:ff9b::a00:1", "::"} {
		if def.permitted(netip.MustParseAddr(a)) {
			t.Errorf("%s permitted by default", a)
		}
	}
	for _, a := range []string{"8.8.8.8", "1.1.1.1", "2606:4700:4700::1111", "::ffff:8.8.8.8"} {
		if !def.permitted(netip.MustParseAddr(a)) {
			t.Errorf("%s refused by default", a)
		}
	}
	p, err := parseEgress("10.20.0.0/16, 192.168.1.5")
	if err != nil {
		t.Fatal(err)
	}
	if !p.permitted(netip.MustParseAddr("10.20.3.4")) || !p.permitted(netip.MustParseAddr("192.168.1.5")) {
		t.Error("allow list ignored")
	}
	if p.permitted(netip.MustParseAddr("10.21.0.1")) || p.permitted(netip.MustParseAddr("127.0.0.1")) {
		t.Error("allow list too wide")
	}
	priv, _ := parseEgress("private")
	if !priv.permitted(netip.MustParseAddr("10.1.2.3")) || !priv.permitted(netip.MustParseAddr("127.0.0.1")) {
		t.Error("private keyword")
	}
	if _, err := parseEgress("intranet"); err == nil {
		t.Error("bad entry accepted")
	}
}

// The drill from the review: an app owner pointed a webhook at the server's
// own admin API and read the answer in the delivery log.
func TestWebhookCannotReachInternalAddresses(t *testing.T) {
	t.Setenv("DBOLLO_WEBHOOK_ALLOW", "none")
	internal := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("internal service reached: %s %s", r.Method, r.URL)
		w.WriteHeader(404)
		w.Write([]byte(`{"error":"internal secret"}`))
	}))
	defer internal.Close()
	s := hookNode(t, testdb.DSN(t), "n1", fastHooks)
	admin, err := s.Login("admin", "admin123")
	must(t, err)
	_, err = s.CreateApp(admin, App{ID: "shop"})
	must(t, err)
	for _, u := range []string{internal.URL + "/api/cluster", "http://localhost:8080/", "http://169.254.169.254/latest/meta-data/",
		"http://[::1]:8080/", "http://10.0.0.1/", "http://0x7f000001/", "http://127.1/"} {
		if _, err := s.CreateWebhook(admin, "shop", u); err == nil {
			t.Errorf("webhook to %s accepted", u)
		} else if !strings.Contains(err.Error(), "内网") && !strings.Contains(err.Error(), "http(s)") {
			t.Logf("%s: %v", u, err)
		}
	}
}

// A name that passes the check when the hook is created but points at an
// internal address when it is delivered (DNS rebinding), or a public
// receiver that redirects inward, is refused at connect time.
func TestWebhookDialChecksResolvedAddress(t *testing.T) {
	reached := make(chan string, 4)
	internal := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { reached <- r.URL.Path }))
	defer internal.Close()
	def, _ := parseEgress("")
	cl := def.client()
	// the dial sees 127.0.0.1 whatever the URL's name said
	req, _ := http.NewRequest("POST", strings.Replace(internal.URL, "127.0.0.1", "localhost", 1)+"/x", nil)
	_, err := cl.Do(req)
	if err == nil || !errors.Is(err, errBlockedAddress) {
		t.Fatalf("dial to localhost: %v", err)
	}
	// redirects are not followed
	allowLocal, _ := parseEgress("127.0.0.0/8")
	redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, internal.URL+"/inner", http.StatusFound)
	}))
	defer redirector.Close()
	resp, err := allowLocal.client().Post(redirector.URL, "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("status %d: redirect followed", resp.StatusCode)
	}
	select {
	case p := <-reached:
		t.Fatalf("internal service reached at %s", p)
	default:
	}
}

// What a receiver answered is shown to admins only; app owners see the
// status code. With an internal receiver allowed, that keeps an internal
// service's answer from every app owner.
func TestWebhookResponseBodyAdminsOnly(t *testing.T) {
	rcv := newTalkingReceiver(t)
	s := hookNode(t, testdb.DSN(t), "a", fastHooks)
	admin, sc := hookApp(t, s, rcv.URL)
	must(t, s.CreateUser(admin, "owner1", "Owner", "Passw0rd!x", false))
	must(t, s.SetMember(admin, "shop", "owner1", RoleOwner))
	owner := &Principal{User: "owner1"}
	if o, err := s.Login("owner1", "Passw0rd!x"); err == nil {
		owner = o
	}
	_, err := s.Publish(admin, sc, PublishInput{Title: "v1"})
	must(t, err)
	eventually(t, 5*time.Second, "delivery failed", func() bool {
		f, _ := s.WebhookDeliveries(admin, "shop", DeliveryFilter{Status: "failed"})
		return len(f) == 1
	})
	a, _ := s.WebhookDeliveries(admin, "shop", DeliveryFilter{Status: "failed"})
	o, err := s.WebhookDeliveries(owner, "shop", DeliveryFilter{Status: "failed"})
	must(t, err)
	if !strings.Contains(a[0].Error, "upstream robot quota exceeded") {
		t.Fatalf("admin should see the answer: %q", a[0].Error)
	}
	if o[0].ResponseCode != 502 || strings.Contains(o[0].Error, "quota") || strings.Contains(o[0].LastStatus, "quota") {
		t.Fatalf("owner sees the answer: %+v", o[0])
	}
	hooks, err := s.Webhooks(owner, "shop")
	must(t, err)
	if strings.Contains(hooks[0].LastStatus, "quota") {
		t.Fatalf("owner sees the answer in the hook list: %q", hooks[0].LastStatus)
	}
}
