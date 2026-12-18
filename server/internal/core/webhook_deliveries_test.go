package core

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Chenfyuan/dbollo/server/internal/testdb"
)

// talkingReceiver answers with a status and a body chosen per request.
type talkingReceiver struct {
	*httptest.Server
	mu   sync.Mutex
	fail bool
	got  []string
}

func newTalkingReceiver(t *testing.T) *talkingReceiver {
	r := &talkingReceiver{fail: true}
	r.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		r.mu.Lock()
		r.got = append(r.got, req.Header.Get("X-Dbollo-Delivery"))
		fail := r.fail
		r.mu.Unlock()
		if fail {
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write([]byte("upstream\n  robot  quota exceeded"))
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(r.Close)
	return r
}

func (r *talkingReceiver) setFail(f bool) { r.mu.Lock(); r.fail = f; r.mu.Unlock() }
func (r *talkingReceiver) requests() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.got...)
}

func TestWebhookDeliveryListAndRetry(t *testing.T) {
	rcv := newTalkingReceiver(t)
	ok := newReceiver(t)
	s := hookNode(t, testdb.DSN(t), "a", fastHooks)
	admin, sc := hookApp(t, s, rcv.URL)
	hooks, err := s.Webhooks(admin, "shop")
	must(t, err)
	bad := hooks[0].ID
	good, err := s.CreateWebhook(admin, "shop", ok.URL)
	must(t, err)

	_, err = s.Publish(admin, sc, PublishInput{Title: "v1"})
	must(t, err)
	eventually(t, 5*time.Second, "one failed and one sent delivery", func() bool {
		failed, _ := s.WebhookDeliveries(admin, "shop", DeliveryFilter{Status: "failed"})
		sent, _ := s.WebhookDeliveries(admin, "shop", DeliveryFilter{Status: "sent"})
		return len(failed) == 1 && len(sent) == 1
	})

	failed, err := s.WebhookDeliveries(admin, "shop", DeliveryFilter{Status: "failed"})
	must(t, err)
	d := failed[0]
	max := len(fastHooks.retry) + 1
	if d.HookID != bad || d.HookURL != rcv.URL || d.Attempts != max || d.MaxAttempts != max || d.NextAt != "" {
		t.Fatalf("failed delivery %+v", d)
	}
	if d.ResponseCode != 502 || !strings.Contains(d.Error, "HTTP 502 Bad Gateway") || !strings.Contains(d.Error, "upstream robot quota exceeded") {
		t.Fatalf("failure reason %q (code %d)", d.Error, d.ResponseCode)
	}
	var pl WebhookPayload
	if err := json.Unmarshal(d.Payload, &pl); err != nil || pl.Event != "release.publish" || pl.Title != "v1" || pl.Namespace != "application" {
		t.Fatalf("payload %s: %v", d.Payload, err)
	}
	sent, err := s.WebhookDeliveries(admin, "shop", DeliveryFilter{HookID: good.ID})
	must(t, err)
	if len(sent) != 1 || sent[0].Status != "sent" || sent[0].ResponseCode != 200 || sent[0].Error != "" {
		t.Fatalf("delivery to the good hook %+v", sent)
	}

	// filters and paging
	must(t, s.SetItem(admin, sc, ItemInput{Key: "k", Value: str("v2")}))
	_, err = s.Publish(admin, sc, PublishInput{Gray: &GrayRules{Labels: []string{"canary"}}})
	must(t, err)
	eventually(t, 5*time.Second, "gray deliveries finish", func() bool { return s.PendingWebhooks() == 0 })
	gray, err := s.WebhookDeliveries(admin, "shop", DeliveryFilter{Event: "release.gray"})
	must(t, err)
	if len(gray) != 2 {
		t.Fatalf("event filter: %d", len(gray))
	}
	all, err := s.WebhookDeliveries(admin, "shop", DeliveryFilter{})
	must(t, err)
	if len(all) != 4 || all[0].ID < all[3].ID {
		t.Fatalf("want 4 newest first, got %+v", all)
	}
	page, err := s.WebhookDeliveries(admin, "shop", DeliveryFilter{Limit: 2})
	must(t, err)
	rest, err := s.WebhookDeliveries(admin, "shop", DeliveryFilter{Limit: 2, Before: page[1].ID})
	must(t, err)
	if len(page) != 2 || len(rest) != 2 || rest[0].ID != all[2].ID || rest[1].ID != all[3].ID {
		t.Fatalf("paging: %v then %v", page, rest)
	}
	var br *BadRequest
	if _, err := s.WebhookDeliveries(admin, "shop", DeliveryFilter{Status: "lost"}); !errors.As(err, &br) {
		t.Fatalf("unknown status filter: %v", err)
	}

	// only owners see deliveries or retry them
	editor := addUser(t, s, admin, "ed")
	must(t, s.SetMember(admin, "shop", "ed", RoleEditor))
	if _, err := s.WebhookDeliveries(editor, "shop", DeliveryFilter{}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("editor listed deliveries: %v", err)
	}
	if err := s.RetryWebhookDelivery(editor, "shop", d.ID); !errors.Is(err, ErrForbidden) {
		t.Fatalf("editor retried: %v", err)
	}
	// a sent delivery cannot be retried, nor one of another app
	var ce *ConflictError
	if err := s.RetryWebhookDelivery(admin, "shop", sent[0].ID); !errors.As(err, &ce) {
		t.Fatalf("retrying a sent delivery: %v", err)
	}
	_, err = s.CreateApp(admin, App{ID: "other"})
	must(t, err)
	if err := s.RetryWebhookDelivery(admin, "other", d.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("retry through another app: %v", err)
	}

	// manual retry: one more attempt with the same delivery id
	before := len(rcv.requests())
	rcv.setFail(false)
	must(t, s.RetryWebhookDelivery(admin, "shop", d.ID))
	eventually(t, 5*time.Second, "retried delivery sent", func() bool {
		ds, _ := s.WebhookDeliveries(admin, "shop", DeliveryFilter{HookID: bad, Event: "release.publish"})
		return len(ds) == 1 && ds[0].Status == "sent"
	})
	got := rcv.requests()
	if len(got) != before+1 || got[len(got)-1] != got[0] {
		t.Fatalf("retry should send once more under the same id: %v", got)
	}
	ds, _ := s.WebhookDeliveries(admin, "shop", DeliveryFilter{HookID: bad, Event: "release.publish"})
	if ds[0].Attempts != max+1 || ds[0].ResponseCode != 204 || ds[0].Error != "" {
		t.Fatalf("after retry %+v", ds[0])
	}

	// a manual retry that fails again stops after that one attempt
	rcv.setFail(true)
	gfail, _ := s.WebhookDeliveries(admin, "shop", DeliveryFilter{HookID: bad, Status: "failed"})
	if len(gfail) != 1 {
		t.Fatalf("want the gray delivery to the bad hook failed, got %+v", gfail)
	}
	n := len(rcv.requests())
	must(t, s.RetryWebhookDelivery(admin, "shop", gfail[0].ID))
	eventually(t, 5*time.Second, "retry to fail again", func() bool {
		ds, _ := s.WebhookDeliveries(admin, "shop", DeliveryFilter{HookID: bad, Status: "failed"})
		return len(ds) == 1 && ds[0].Attempts == max+1
	})
	time.Sleep(150 * time.Millisecond)
	if extra := len(rcv.requests()) - n; extra != 1 {
		t.Fatalf("a failed manual retry made %d requests, want 1", extra)
	}

	log, err := s.AuditLog(admin, "shop", 0, 50)
	must(t, err)
	retries := 0
	for _, e := range log {
		if e.Action == "webhook.retry" {
			retries++
		}
	}
	if retries != 2 {
		t.Fatalf("%d retries audited, want 2", retries)
	}
}

func TestDescribeStatus(t *testing.T) {
	for _, c := range []struct {
		in   string
		code int
		want string
	}{
		{"", 0, ""},
		{"200 @ 2026-12-18T10:00:00Z", 200, ""},
		{"500 @ 2026-12-18T10:00:00Z", 500, "HTTP 500 Internal Server Error"},
		{"404 @ 2026-12-18T10:00:00Z | no such route", 404, "HTTP 404 Not Found：no such route"},
		{"error: Post \"http://x\": dial tcp: connection refused", 0, "请求失败：Post \"http://x\": dial tcp: connection refused"},
		{"hook disabled", 0, "Webhook 已停用"},
		{"weird", 0, "weird"},
	} {
		code, reason := describeStatus(c.in)
		if code != c.code || reason != c.want {
			t.Errorf("describeStatus(%q) = %d %q, want %d %q", c.in, code, reason, c.code, c.want)
		}
	}
	if got := bodySnippet([]byte(strings.Repeat("ab ", 200))); len([]rune(got)) != 201 || !strings.HasSuffix(got, "…") {
		t.Errorf("long body snippet %q", got)
	}
}
