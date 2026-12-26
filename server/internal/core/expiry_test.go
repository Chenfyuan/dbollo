package core

import (
	"strings"
	"testing"
	"time"
)

func queuedEvents(t *testing.T, s *Service, app string) []string {
	t.Helper()
	rows, err := s.DB.Query(`SELECT event, payload FROM webhook_deliveries WHERE app_id = ? ORDER BY id`, app)
	must(t, err)
	defer rows.Close()
	var out []string
	for rows.Next() {
		var ev, pl string
		must(t, rows.Scan(&ev, &pl))
		out = append(out, ev+" "+pl)
	}
	return out
}

func TestSecretExpiryReminders(t *testing.T) {
	s, admin := newTestService(t)
	clock := time.Date(2027, 1, 1, 9, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return clock }
	_, err := s.CreateApp(admin, App{ID: "bot"})
	must(t, err)
	// a webhook row is enough to queue deliveries; nothing is sent in this test
	_, err = s.DB.Exec(`INSERT INTO webhooks(app_id, url, secret, enabled, created_at) VALUES('bot', 'https://hooks.example.com/dbollo', 'x', 1, ?)`, s.ts())
	must(t, err)
	sc := Scope{"bot", "PRO", "default", "application"}
	must(t, s.SetItem(admin, sc, ItemInput{Key: "llm.api_key", Value: str("sk-old"), Secret: true}))
	must(t, s.SetItem(admin, sc, ItemInput{Key: "llm.model", Value: str("big")}))

	if _, err := s.SetExpiry(admin, sc, "llm.model", ExpiryInput{ExpiresAt: "2027-02-01"}); err == nil {
		t.Fatal("expiry on a plain item accepted")
	}
	if _, err := s.SetExpiry(admin, sc, "llm.api_key", ExpiryInput{ExpiresAt: "next week"}); err == nil {
		t.Fatal("bad date accepted")
	}
	e, err := s.SetExpiry(admin, sc, "llm.api_key", ExpiryInput{ExpiresAt: "2027-01-20", RemindDays: 7})
	must(t, err)
	if e.State != "ok" || e.RemindDays != 7 || e.ExpiresAt != "2027-01-20T23:59:59Z" || e.RotatedBy != "admin" {
		t.Fatalf("%+v", e)
	}

	// nothing to say while outside the window
	if n := s.RunExpiry(clock); n != 0 {
		t.Fatalf("early reminder: %d", n)
	}
	// inside the window: one reminder, sent once
	clock = time.Date(2027, 1, 15, 9, 0, 0, 0, time.UTC)
	if n := s.RunExpiry(clock); n != 1 {
		t.Fatalf("reminder: %d", n)
	}
	s.RunExpiry(clock)
	list, err := s.ExpiringSecrets(admin)
	must(t, err)
	if len(list) != 1 || list[0].State != "expiring" || list[0].DaysLeft != 5 {
		t.Fatalf("%+v", list)
	}
	st, err := s.NamespaceState(admin, sc)
	must(t, err)
	for _, it := range st.Items {
		if it.Key == "llm.api_key" && (it.Expiry == nil || it.Expiry.State != "expiring") {
			t.Fatalf("state item %+v", it)
		}
		if it.Key == "llm.model" && it.Expiry != nil {
			t.Fatal("plain item has expiry")
		}
	}
	// past the date: the expired notice, once
	clock = time.Date(2027, 1, 21, 9, 0, 0, 0, time.UTC)
	s.RunExpiry(clock)
	s.RunExpiry(clock)
	ev := queuedEvents(t, s, "bot")
	if len(ev) != 2 || !strings.HasPrefix(ev[0], "secret.expiring ") || !strings.HasPrefix(ev[1], "secret.expired ") {
		t.Fatalf("%v", ev)
	}
	for _, e := range ev {
		if strings.Contains(e, "sk-old") || !strings.Contains(e, `"key":"llm.api_key"`) {
			t.Fatalf("payload %s", e)
		}
	}

	// rotating the value records who and when; a new expiry restarts reminders
	must(t, s.SetItem(admin, sc, ItemInput{Key: "llm.api_key", Value: str("sk-new"), Secret: true}))
	e, err = s.SetExpiry(admin, sc, "llm.api_key", ExpiryInput{ExpiresAt: "2027-06-30"})
	must(t, err)
	if e.RotatedAt != clock.Format(time.RFC3339Nano) || e.State != "ok" || e.RemindDays != DefaultRemindDays {
		t.Fatalf("after rotation %+v", e)
	}
	// keeping the value (nil) or rewriting the same value is not a rotation
	clock = clock.Add(time.Hour)
	must(t, s.SetItem(admin, sc, ItemInput{Key: "llm.api_key", Comment: "主 Key", Secret: true}))
	must(t, s.SetItem(admin, sc, ItemInput{Key: "llm.api_key", Value: str("sk-new"), Secret: true}))
	ex, err := s.expiriesFor(s.DB, sc)
	must(t, err)
	if ex["llm.api_key"].RotatedAt == clock.Format(time.RFC3339Nano) {
		t.Fatal("unchanged value counted as rotation")
	}

	// clearing the expiry, then deleting the item, drops the record
	e, err = s.SetExpiry(admin, sc, "llm.api_key", ExpiryInput{})
	must(t, err)
	if e.ExpiresAt != "" || e.State != "ok" {
		t.Fatalf("%+v", e)
	}
	must(t, s.DeleteItem(admin, sc, "llm.api_key"))
	ex, _ = s.expiriesFor(s.DB, sc)
	if len(ex) != 0 {
		t.Fatalf("record left after delete: %+v", ex)
	}
}

func TestExpiringSecretsRespectsAppAccess(t *testing.T) {
	s, admin := newTestService(t)
	clock := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return clock }
	bob := addUser(t, s, admin, "bob")
	for _, id := range []string{"app-a", "app-b"} {
		_, err := s.CreateApp(admin, App{ID: id})
		must(t, err)
		sc := Scope{id, "DEV", "default", "application"}
		must(t, s.SetItem(admin, sc, ItemInput{Key: "k", Value: str("v"), Secret: true}))
		_, err = s.SetExpiry(admin, sc, "k", ExpiryInput{ExpiresAt: "2027-01-03"})
		must(t, err)
	}
	must(t, s.SetMember(admin, "app-a", "bob", RoleViewer))
	list, err := s.ExpiringSecrets(bob)
	must(t, err)
	if len(list) != 1 || list[0].Scope.App != "app-a" {
		t.Fatalf("%+v", list)
	}
	if _, err := s.SetExpiry(bob, Scope{"app-a", "DEV", "default", "application"}, "k", ExpiryInput{ExpiresAt: "2027-02-01"}); err == nil {
		t.Fatal("viewer set an expiry")
	}
}
