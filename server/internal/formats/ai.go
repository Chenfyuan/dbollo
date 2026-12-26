package formats

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"sync"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

// AI configuration formats (2.0, roadmap item A1).
//
// A prompt namespace stores items like properties: each key is one prompt
// template that may use {{variable}} placeholders. The namespace schema is
// the variable declaration: a JSON Schema whose top-level "properties" name
// the variables templates may use, so a template can only reference
// declared variables.
//
// A model-route namespace is a JSON document checked against the built-in
// ModelRouteSchema before the namespace's own schema.
const (
	Prompt     = "prompt"
	ModelRoute = "model-route"
)

// IsDocument reports whether a namespace keeps its whole body under
// ContentKey (json, yaml, text, model-route) rather than as separate items
// (properties, prompt).
func IsDocument(f string) bool { return f != Properties && f != Prompt }

// Base is the format whose parser, merge rules and file form f shares:
// prompt is stored like properties and model-route is JSON.
func Base(f string) string {
	switch f {
	case Prompt:
		return Properties
	case ModelRoute:
		return JSON
	}
	return f
}

// ModelRouteSchema is the built-in schema of model-route namespaces.
// Other fields are allowed so teams can add their own (a provider region,
// prompt cache switches); the namespace schema can restrict them further.
const ModelRouteSchema = `{
  "type": "object",
  "required": ["model"],
  "properties": {
    "model": { "type": "string", "minLength": 1 },
    "provider": { "type": "string", "minLength": 1 },
    "temperature": { "type": "number", "minimum": 0, "maximum": 2 },
    "topP": { "type": "number", "minimum": 0, "maximum": 1 },
    "maxTokens": { "type": "integer", "minimum": 1 },
    "timeoutMs": { "type": "integer", "minimum": 1 },
    "fallbackModels": { "type": "array", "items": { "type": "string", "minLength": 1 }, "uniqueItems": true },
    "tools": { "type": "array", "items": { "type": "string", "minLength": 1 }, "uniqueItems": true }
  }
}`

var routeSchema = sync.OnceValue(func() *jsonschema.Schema {
	s, err := CompileSchema(ModelRouteSchema)
	if err != nil {
		panic(err)
	}
	return s
})

func validateRoute(obj any) []Issue {
	if iss := schemaIssues(routeSchema(), obj); len(iss) > 0 {
		return iss
	}
	m, _ := obj.(map[string]any)
	model, _ := m["model"].(string)
	if fb, ok := m["fallbackModels"].([]any); ok {
		for i, x := range fb {
			if x == model {
				return []Issue{{Path: fmt.Sprintf("/fallbackModels/%d", i), Message: "降级模型不能和 model 相同"}}
			}
		}
	}
	return nil
}

// varRe is a variable reference: a name, optionally followed by .field
// parts to reach into an object variable.
var varRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*(\.[A-Za-z_][A-Za-z0-9_]*)*$`)

// TemplateVars returns the variables a prompt template references, in order
// of first use, and the syntax problems found. Only {{name}} placeholders
// (spaces inside the braces allowed) are recognized; a lone "}}" is plain
// text so JSON examples in a prompt stay valid.
func TemplateVars(t string) (vars []string, problems []string) {
	seen := map[string]bool{}
	for off := 0; ; {
		i := strings.Index(t[off:], "{{")
		if i < 0 {
			return vars, problems
		}
		i += off
		line := strings.Count(t[:i], "\n") + 1
		j := strings.Index(t[i+2:], "}}")
		if j < 0 {
			problems = append(problems, fmt.Sprintf("第 %d 行的 {{ 没有对应的 }}", line))
			return vars, problems
		}
		inner := strings.TrimSpace(t[i+2 : i+2+j])
		off = i + 2 + j + 2
		if !varRe.MatchString(inner) {
			problems = append(problems, fmt.Sprintf("第 %d 行的 {{%s}} 不是合法的变量：变量名只能包含字母、数字和 _，不能以数字开头，用 . 取对象的字段", line, inner))
			continue
		}
		if !seen[inner] {
			seen[inner] = true
			vars = append(vars, inner)
		}
	}
}

// DeclaredVars reads the variable names a prompt namespace schema declares:
// the keys of its top-level "properties".
func DeclaredVars(schema string) ([]string, error) {
	if strings.TrimSpace(schema) == "" {
		return nil, nil
	}
	var doc struct {
		Properties json.RawMessage `json:"properties"`
	}
	if err := json.Unmarshal([]byte(schema), &doc); err != nil {
		return nil, fmt.Errorf("变量声明不是合法 JSON: %w", err)
	}
	if len(doc.Properties) == 0 {
		return nil, nil
	}
	var props map[string]json.RawMessage
	if err := json.Unmarshal(doc.Properties, &props); err != nil || props == nil {
		return nil, fmt.Errorf("变量声明的 properties 必须是对象，每个字段是一个变量")
	}
	out := make([]string, 0, len(props))
	for k := range props {
		out = append(out, k)
	}
	sort.Strings(out)
	return out, nil
}

// CheckSchema checks a namespace schema when it is saved: it must compile,
// and for a prompt namespace every declared variable needs a valid name.
func CheckSchema(format, schema string) error {
	if _, err := CompileSchema(schema); err != nil {
		return err
	}
	if format != Prompt {
		return nil
	}
	names, err := DeclaredVars(schema)
	if err != nil {
		return err
	}
	for _, n := range names {
		if strings.Contains(n, ".") || !varRe.MatchString(n) {
			return fmt.Errorf("变量名 %q 不合法：只能包含字母、数字和 _，不能以数字开头", n)
		}
	}
	return nil
}

// ValidatePrompt checks prompt items: valid keys, template syntax and that
// every variable is declared in one of schemas (an associated public prompt
// namespace passes its own and the public declaration).
func ValidatePrompt(items map[string]string, schemas ...string) []Issue {
	keys := make([]string, 0, len(items))
	for k := range items {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	declared := map[string]bool{}
	for _, s := range schemas {
		names, err := DeclaredVars(s)
		if err != nil {
			return []Issue{{Message: err.Error()}}
		}
		for _, n := range names {
			declared[n] = true
		}
	}
	var issues []Issue
	for _, k := range keys {
		if !ValidKey(k) {
			issues = append(issues, Issue{Path: k, Message: "key 只能包含字母、数字和 _ . - : [ ] / @"})
			continue
		}
		vars, problems := TemplateVars(items[k])
		for _, p := range problems {
			issues = append(issues, Issue{Path: k, Message: p})
		}
		var missing []string
		for _, v := range vars {
			root, _, _ := strings.Cut(v, ".")
			if !declared[root] && !contains(missing, root) {
				missing = append(missing, root)
			}
		}
		if len(missing) > 0 {
			issues = append(issues, Issue{Path: k, Message: "用到了未声明的变量 " + strings.Join(missing, "、") + "，请在命名空间设置的变量声明里加上"})
		}
	}
	return issues
}

func contains(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

func schemaIssues(s *jsonschema.Schema, obj any) []Issue {
	if s == nil {
		return nil
	}
	if err := s.Validate(toJSONCompatible(obj)); err != nil {
		if ve, ok := err.(*jsonschema.ValidationError); ok {
			return flatten(ve)
		}
		return []Issue{{Message: err.Error()}}
	}
	return nil
}
