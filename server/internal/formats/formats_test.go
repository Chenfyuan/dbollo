package formats

import "testing"

func TestPropertiesRoundTrip(t *testing.T) {
	in := map[string]string{"a.b": "line1\nline2", "c": "x=y", "d": " lead", "e": "trail  ", "f": "  ", "g": "\\u4e2d"}
	out, iss := ParseProperties(Render(Properties, in))
	if len(iss) > 0 {
		t.Fatal(iss)
	}
	for k, v := range in {
		if out[k] != v {
			t.Fatalf("%s: %q != %q", k, out[k], v)
		}
	}
	m, _ := ParseProperties("# c\n! c2\nk1: v1\nk2 = v2 \\\n  more\n\n")
	if m["k1"] != "v1" || m["k2"] != "v2 more" {
		t.Fatalf("%v", m)
	}
	if _, iss := ParseProperties("a=1\na=2\n"); len(iss) == 0 {
		t.Fatal("duplicate key not reported")
	}
}

func TestValidateFormats(t *testing.T) {
	if iss := Validate(YAML, map[string]string{ContentKey: "a: [1,"}, ""); len(iss) == 0 {
		t.Fatal("bad yaml accepted")
	}
	s := `{"type":"object","properties":{"port":{"type":"integer","maximum":65535},"debug":{"type":"boolean"}}}`
	if iss := Validate(Properties, map[string]string{"port": "8080", "debug": "true"}, s); len(iss) != 0 {
		t.Fatal(iss)
	}
	if iss := Validate(Properties, map[string]string{"port": "99999"}, s); len(iss) != 1 || iss[0].Path != "/port" {
		t.Fatalf("%v", iss)
	}
	if iss := Validate(YAML, map[string]string{ContentKey: "port: 70000\n"}, s); len(iss) != 1 {
		t.Fatalf("yaml schema %v", iss)
	}
	if iss := Validate(Text, map[string]string{ContentKey: "anything"}, ""); len(iss) != 0 {
		t.Fatal(iss)
	}
}

func TestDiffAndKeys(t *testing.T) {
	ch := Diff(map[string]string{"a": "1", "b": "2"}, map[string]string{"b": "3", "c": "4"})
	if len(ch) != 3 || ch[0].Type != "deleted" || ch[1].Type != "modified" || ch[2].Type != "added" {
		t.Fatalf("%+v", ch)
	}
	for _, k := range []string{"spring.datasource.url", "a-b_c:d", "list[0]"} {
		if !ValidKey(k) {
			t.Fatal(k)
		}
	}
	for _, k := range []string{"", "has space", "中文"} {
		if ValidKey(k) {
			t.Fatal(k)
		}
	}
}

func TestMerge(t *testing.T) {
	j, err := Merge(JSON, `{"db":{"host":"a","port":1},"list":[1,2],"x":1}`, `{"db":{"host":"b"},"list":[3],"y":true}`)
	if err != nil {
		t.Fatal(err)
	}
	want := "{\n  \"db\": {\n    \"host\": \"b\",\n    \"port\": 1\n  },\n  \"list\": [\n    3\n  ],\n  \"x\": 1,\n  \"y\": true\n}\n"
	if j != want {
		t.Fatalf("json merge:\n%s", j)
	}
	y, err := Merge(YAML, "db:\n  host: a # main\n  port: 1\nz: 1\n", "db:\n  host: b\nnew: 2\n")
	if err != nil {
		t.Fatal(err)
	}
	if y != "db:\n  host: b\n  port: 1\nz: 1\nnew: 2\n" {
		t.Fatalf("yaml merge:\n%q", y)
	}
	if m, _ := Merge(Text, "base", "  "); m != "base" {
		t.Fatal("blank text override should keep base")
	}
	if m, _ := Merge(JSON, `{"a":1}`, ""); m != `{"a":1}` {
		t.Fatal("empty override must keep base verbatim")
	}
	p, _ := MergeItems(Properties, map[string]string{"a": "1", "b": "2"}, map[string]string{"b": "3"})
	if p["a"] != "1" || p["b"] != "3" {
		t.Fatalf("props merge %v", p)
	}
}
