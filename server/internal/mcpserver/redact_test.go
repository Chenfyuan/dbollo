package mcpserver

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestRedactText(t *testing.T) {
	r, err := NewRedactor("")
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct{ name, in, want string }{
		{"properties", "db.url=jdbc:mysql://h/db\ndb.password=hunter2\ntimeout=30",
			"db.url=jdbc:mysql://h/db\ndb.password=" + Mask + "\ntimeout=30"},
		{"properties spaces", "spring.datasource.password = hunter2", "spring.datasource.password = " + Mask},
		{"yaml", "datasource:\n  url: jdbc:x\n  password: hunter2\n  token: \"abc-123\"\n",
			"datasource:\n  url: jdbc:x\n  password: " + Mask + "\n  token: \"" + Mask + "\"\n"},
		{"yaml nested block kept", "secrets:\n  db: x\n", "secrets:\n  db: x\n"},
		{"json pretty", "{\n  \"apiKey\": \"sk-1\",\n  \"name\": \"orders\"\n}", "{\n  \"apiKey\": \"" + Mask + "\",\n  \"name\": \"orders\"\n}"},
		{"json one line", `{"db":{"password":"hunter2","port":3306},"clientSecret":"s3"}`,
			`{"db":{"password":"` + Mask + `","port":3306},"clientSecret":"` + Mask + `"}`},
		{"xml", "<db><password>hunter2</password><host>h</host></db>", "<db><password>" + Mask + "</password><host>h</host></db>"},
		{"query string", "jdbc:mysql://h/db?user=app&password=hunter2&ssl=true", "jdbc:mysql://h/db?user=app&password=" + Mask + "&ssl=true"},
		{"url userinfo", "redis://:hunter2@cache:6379/0 and mysql://app:pw1@db:3306/x",
			"redis://:" + Mask + "@cache:6379/0 and mysql://app:" + Mask + "@db:3306/x"},
		{"small numbers kept", "llm.max_tokens=4096\ntoken.ttl=30", "llm.max_tokens=4096\ntoken.ttl=30"},
		{"booleans and placeholders kept", "auth.token.enabled=true\ndb.password=${DB_PASSWORD}", "auth.token.enabled=true\ndb.password=${DB_PASSWORD}"},
		{"plain prose kept", "rotates the token every day", "rotates the token every day"},
		{"one-line actor kept", "token:ci-bot", "token:ci-bot"},
		{"already masked", "db.password=" + Mask, "db.password=" + Mask},
	}
	for _, c := range cases {
		if got := r.Text(c.in); got != c.want {
			t.Errorf("%s:\n got %q\nwant %q", c.name, got, c.want)
		}
	}
}

func TestRedactJSON(t *testing.T) {
	r, _ := NewRedactor("")
	in := `{
	  "items": [
	    {"key": "db.password", "value": "hunter2", "secret": false},
	    {"key": "db.host", "value": "10.0.0.5", "secret": false},
	    {"key": "api.key", "value": "••••••", "secret": true}
	  ],
	  "changes": [{"key": "oauth.client-secret", "type": "modified", "old": "a1", "new": "b2"}],
	  "content": {"db.password": "hunter2", "db.url": "mysql://u:pw@h/db", "content": "password: x9\nhost: h"},
	  "compare": [{"key": "token", "left": "t1", "right": "t2"}],
	  "detail": {"key": "db.password", "old": "", "new": "hunter3"},
	  "secrets": ["api.key"],
	  "scope": {"app": "orders", "env": "DEV"}
	}`
	var v any
	if err := json.Unmarshal([]byte(in), &v); err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(r.JSON(v))
	out := string(b)
	for _, leak := range []string{"hunter2", "hunter3", "a1", "b2", "t1", "t2", ":pw@", "x9"} {
		if strings.Contains(out, leak) {
			t.Errorf("%q leaked: %s", leak, out)
		}
	}
	for _, keep := range []string{"10.0.0.5", "db.password", `"secrets":["api.key"]`, `"app":"orders"`, "host: h"} {
		if !strings.Contains(out, keep) {
			t.Errorf("%q missing: %s", keep, out)
		}
	}
}

func TestRedactOff(t *testing.T) {
	r, err := NewRedactor("off")
	if err != nil {
		t.Fatal(err)
	}
	if got := r.Text("db.password=hunter2"); got != "db.password=hunter2" {
		t.Errorf("off still masked: %q", got)
	}
	// URL passwords stay hidden even with name-based masking off
	if got := r.Text("mysql://u:pw@h/db"); got != "mysql://u:"+Mask+"@h/db" {
		t.Errorf("url: %q", got)
	}
	if _, err := NewRedactor("(["); err == nil {
		t.Error("bad regexp accepted")
	}
	custom, _ := NewRedactor("license")
	if got := custom.Text("app.license=ABC-DEF\ndb.password=x"); got != "app.license="+Mask+"\ndb.password=x" {
		t.Errorf("custom: %q", got)
	}
}
