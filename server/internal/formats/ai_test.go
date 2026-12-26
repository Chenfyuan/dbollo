package formats

import (
	"strings"
	"testing"
)

func TestTemplateVars(t *testing.T) {
	vars, probs := TemplateVars("你好 {{ name }}，订单 {{order.id}} 和 {{name}}。JSON 示例：{\"a\": {\"b\": 1}}")
	if len(probs) != 0 || strings.Join(vars, ",") != "name,order.id" {
		t.Fatalf("vars %v problems %v", vars, probs)
	}
	if _, probs := TemplateVars("第一行\n{{1abc}} {{a-b}}"); len(probs) != 2 || !strings.Contains(probs[0], "第 2 行") {
		t.Fatalf("%v", probs)
	}
	if _, probs := TemplateVars("ok {{name}} then {{ broken"); len(probs) != 1 || !strings.Contains(probs[0], "没有对应") {
		t.Fatalf("%v", probs)
	}
}

func TestValidatePrompt(t *testing.T) {
	schema := `{"type":"object","properties":{"name":{"type":"string"},"order":{"type":"object"}}}`
	ok := map[string]string{"greeting": "你好 {{name}}", "summary": "订单 {{order.id}}", "plain": "没有变量"}
	if iss := Validate(Prompt, ok, schema); len(iss) != 0 {
		t.Fatal(iss)
	}
	iss := Validate(Prompt, map[string]string{"greeting": "你好 {{name}}，{{city}} 的 {{user.age}}"}, schema)
	if len(iss) != 1 || iss[0].Path != "greeting" || !strings.Contains(iss[0].Message, "city、user") {
		t.Fatalf("%v", iss)
	}
	if iss := Validate(Prompt, map[string]string{"greeting": "{{name}}"}, ""); len(iss) != 1 {
		t.Fatalf("no declaration should reject every variable: %v", iss)
	}
	if iss := Validate(Prompt, map[string]string{"bad key": "x"}, ""); len(iss) != 1 {
		t.Fatalf("%v", iss)
	}
	// an association may use variables declared on either side
	if iss := ValidatePrompt(map[string]string{"g": "{{name}} {{extra}}"}, schema, `{"properties":{"extra":{}}}`); len(iss) != 0 {
		t.Fatal(iss)
	}
}

func TestCheckSchema(t *testing.T) {
	if err := CheckSchema(Prompt, `{"properties":{"user_name":{"type":"string"}}}`); err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{`{"properties":{"a.b":{}}}`, `{"properties":{"1x":{}}}`, `{"properties":[]}`, `{`} {
		if err := CheckSchema(Prompt, s); err == nil {
			t.Fatalf("%s accepted", s)
		}
	}
	if err := CheckSchema(Properties, `{"properties":{"a.b":{}}}`); err != nil {
		t.Fatal(err)
	}
}

func TestModelRoute(t *testing.T) {
	good := `{"model":"gpt-x","temperature":0.2,"maxTokens":1024,"timeoutMs":30000,"fallbackModels":["small"],"tools":["search"],"region":"cn"}`
	if iss := Validate(ModelRoute, map[string]string{ContentKey: good}, ""); len(iss) != 0 {
		t.Fatal(iss)
	}
	cases := map[string]string{
		`{"temperature":0.2}`:                  "",
		`{"model":"m","temperature":3}`:        "/temperature",
		`{"model":"m","maxTokens":0}`:          "/maxTokens",
		`{"model":"m","maxTokens":1.5}`:        "/maxTokens",
		`{"model":"m","fallbackModels":["m"]}`: "/fallbackModels/0",
		`{"model":"m","tools":["a","a"]}`:      "/tools",
		`[]`:                                   "",
		`{"model":`:                            "",
	}
	for doc, path := range cases {
		iss := Validate(ModelRoute, map[string]string{ContentKey: doc}, "")
		if len(iss) == 0 {
			t.Fatalf("%s accepted", doc)
		}
		if path != "" && iss[0].Path != path {
			t.Fatalf("%s: %v", doc, iss)
		}
	}
	// the namespace schema adds constraints on top of the built-in one
	own := `{"properties":{"model":{"enum":["gpt-x"]}}}`
	if iss := Validate(ModelRoute, map[string]string{ContentKey: `{"model":"other"}`}, own); len(iss) != 1 || iss[0].Path != "/model" {
		t.Fatalf("%v", iss)
	}
}

func TestAIFormatsStorage(t *testing.T) {
	if !Valid(Prompt) || !Valid(ModelRoute) || IsDocument(Prompt) || !IsDocument(ModelRoute) || IsDocument(Properties) || !IsDocument(Text) {
		t.Fatal("format kinds")
	}
	if Render(ModelRoute, map[string]string{ContentKey: "{}"}) != "{}" {
		t.Fatal("model-route render")
	}
	if Render(Prompt, map[string]string{"a": "line1\nline2"}) != "a = line1\\nline2\n" {
		t.Fatal("prompt render")
	}
	m, err := MergeItems(ModelRoute, map[string]string{ContentKey: `{"model":"a","maxTokens":10}`}, map[string]string{ContentKey: `{"model":"b"}`})
	if err != nil || !strings.Contains(m[ContentKey], `"maxTokens": 10`) || !strings.Contains(m[ContentKey], `"model": "b"`) {
		t.Fatalf("%v %v", m, err)
	}
	m, _ = MergeItems(Prompt, map[string]string{"a": "1", "b": "2"}, map[string]string{"b": "3"})
	if m["a"] != "1" || m["b"] != "3" {
		t.Fatalf("%v", m)
	}
}

func TestSchemaMessagesInChinese(t *testing.T) {
	s := `{"type":"object","required":["port","mode"],"properties":{"port":{"type":"integer","maximum":65535},"mode":{"enum":["a","b"]},"name":{"type":"string","minLength":2}}}`
	iss := Validate(JSON, map[string]string{ContentKey: `{"port":70000,"name":"x"}`}, s)
	got := map[string]string{}
	for _, i := range iss {
		got[i.Path] = i.Message
	}
	want := map[string]string{"/": "缺少必填字段 mode", "/port": "不能大于 65535，实际是 70000", "/name": "长度不能少于 2 个字符，实际是 1"}
	for p, m := range want {
		if got[p] != m {
			t.Fatalf("%s: %q (all %v)", p, got[p], iss)
		}
	}
	iss = Validate(JSON, map[string]string{ContentKey: `{"port":"80","mode":"c"}`}, s)
	got = map[string]string{}
	for _, i := range iss {
		got[i.Path] = i.Message
	}
	if got["/port"] != "类型应为 整数，实际是 字符串" || got["/mode"] != `值必须是其中之一："a"、"b"` {
		t.Fatalf("%v", iss)
	}
	iss = Validate(ModelRoute, map[string]string{ContentKey: `{"model":"m","temperature":2.5}`}, "")
	if len(iss) != 1 || iss[0].Message != "不能大于 2，实际是 2.5" {
		t.Fatalf("%v", iss)
	}
}
