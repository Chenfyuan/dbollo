// Package formats parses, validates and diffs configuration content.
//
// A namespace is either an item format ("properties", or "prompt" whose
// values are prompt templates) or a document format (json, yaml, text,
// model-route) whose whole body is kept under the
// single key "content", the same convention Apollo uses so that releases,
// diffs and the client protocol can treat every namespace as a flat map.
package formats

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"golang.org/x/text/language"
	"golang.org/x/text/message"
	"gopkg.in/yaml.v3"
)

const (
	Properties = "properties"
	JSON       = "json"
	YAML       = "yaml"
	Text       = "text"

	// ContentKey is the item key that holds the body of document formats.
	ContentKey = "content"
)

// Valid reports whether f is a supported format.
func Valid(f string) bool {
	switch f {
	case Properties, JSON, YAML, Text, Prompt, ModelRoute:
		return true
	}
	return false
}

var keyRe = regexp.MustCompile(`^[A-Za-z0-9_.\-:\[\]/@]{1,256}$`)

// ValidKey checks a property key.
func ValidKey(k string) bool { return keyRe.MatchString(k) }

// Issue is one validation problem, pointed at a key or a JSON path.
type Issue struct {
	Path    string `json:"path"`
	Message string `json:"message"`
}

func (i Issue) Error() string {
	if i.Path == "" {
		return i.Message
	}
	return i.Path + ": " + i.Message
}

// ToObject turns namespace content into a generic value for schema
// validation. Properties become an object; numeric and boolean looking
// values are coerced so a schema can say {"type":"integer"}.
func ToObject(format string, items map[string]string) (any, []Issue) {
	switch Base(format) {
	case Properties:
		obj := map[string]any{}
		for k, v := range items {
			obj[k] = coerce(v)
		}
		return obj, nil
	case JSON:
		var v any
		dec := json.NewDecoder(strings.NewReader(items[ContentKey]))
		dec.UseNumber()
		if err := dec.Decode(&v); err != nil {
			return nil, []Issue{{Message: "JSON 解析失败: " + err.Error()}}
		}
		if dec.More() {
			return nil, []Issue{{Message: "JSON 解析失败: 存在多余内容"}}
		}
		return normalizeNumbers(v), nil
	case YAML:
		var v any
		if err := yaml.Unmarshal([]byte(items[ContentKey]), &v); err != nil {
			return nil, []Issue{{Message: "YAML 解析失败: " + err.Error()}}
		}
		return normalizeYAML(v), nil
	default:
		return items[ContentKey], nil
	}
}

func coerce(v string) any {
	switch v {
	case "true":
		return true
	case "false":
		return false
	}
	if i, err := strconv.ParseInt(v, 10, 64); err == nil {
		return i
	}
	if f, err := strconv.ParseFloat(v, 64); err == nil && strings.ContainsAny(v, ".eE") {
		return f
	}
	return v
}

func normalizeNumbers(v any) any {
	switch t := v.(type) {
	case json.Number:
		if i, err := t.Int64(); err == nil {
			return i
		}
		f, _ := t.Float64()
		return f
	case map[string]any:
		for k, x := range t {
			t[k] = normalizeNumbers(x)
		}
		return t
	case []any:
		for i, x := range t {
			t[i] = normalizeNumbers(x)
		}
		return t
	}
	return v
}

func normalizeYAML(v any) any {
	switch t := v.(type) {
	case map[string]any:
		for k, x := range t {
			t[k] = normalizeYAML(x)
		}
		return t
	case map[any]any:
		m := map[string]any{}
		for k, x := range t {
			m[fmt.Sprint(k)] = normalizeYAML(x)
		}
		return m
	case []any:
		for i, x := range t {
			t[i] = normalizeYAML(x)
		}
		return t
	case int:
		return int64(t)
	}
	return v
}

// CompileSchema compiles a JSON Schema document.
func CompileSchema(schema string) (*jsonschema.Schema, error) {
	if strings.TrimSpace(schema) == "" {
		return nil, nil
	}
	doc, err := jsonschema.UnmarshalJSON(strings.NewReader(schema))
	if err != nil {
		return nil, fmt.Errorf("schema 不是合法 JSON: %w", err)
	}
	c := jsonschema.NewCompiler()
	if err := c.AddResource("schema.json", doc); err != nil {
		return nil, err
	}
	s, err := c.Compile("schema.json")
	if err != nil {
		return nil, fmt.Errorf("schema 编译失败: %w", err)
	}
	return s, nil
}

// Validate parses content in its format and, when schema is set, checks it
// against the JSON Schema. It returns every problem found.
func Validate(format string, items map[string]string, schema string) []Issue {
	if format == Prompt {
		return ValidatePrompt(items, schema)
	}
	if format == Properties {
		var issues []Issue
		for k := range items {
			if !ValidKey(k) {
				issues = append(issues, Issue{Path: k, Message: "key 只能包含字母、数字和 _ . - : [ ] / @"})
			}
		}
		if len(issues) > 0 {
			return issues
		}
	}
	obj, issues := ToObject(format, items)
	if len(issues) > 0 {
		return issues
	}
	if format == ModelRoute {
		if issues := validateRoute(obj); len(issues) > 0 {
			return issues
		}
	}
	s, err := CompileSchema(schema)
	if err != nil {
		return []Issue{{Message: err.Error()}}
	}
	return schemaIssues(s, obj)
}

// jsonschema/v6 expects values as produced by encoding/json with numbers as
// json.Number or float64; round trip to be safe with ints.
func toJSONCompatible(v any) any {
	b, err := json.Marshal(v)
	if err != nil {
		return v
	}
	out, err := jsonschema.UnmarshalJSON(bytes.NewReader(b))
	if err != nil {
		return v
	}
	return out
}

var printer = message.NewPrinter(language.English)

func flatten(ve *jsonschema.ValidationError) []Issue {
	var out []Issue
	var walk func(e *jsonschema.ValidationError)
	walk = func(e *jsonschema.ValidationError) {
		if len(e.Causes) == 0 {
			path := "/" + strings.Join(e.InstanceLocation, "/")
			out = append(out, Issue{Path: path, Message: schemaMessage(e.ErrorKind)})
			return
		}
		for _, c := range e.Causes {
			walk(c)
		}
	}
	walk(ve)
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out
}

// Change describes one key level difference.
type Change struct {
	Key    string `json:"key"`
	Type   string `json:"type"` // added | modified | deleted
	Old    string `json:"old,omitempty"`
	New    string `json:"new,omitempty"`
	Secret bool   `json:"secret,omitempty"`
}

// Diff compares two flat maps and returns sorted changes.
func Diff(oldM, newM map[string]string) []Change {
	out := []Change{}
	for k, nv := range newM {
		ov, ok := oldM[k]
		switch {
		case !ok:
			out = append(out, Change{Key: k, Type: "added", New: nv})
		case ov != nv:
			out = append(out, Change{Key: k, Type: "modified", Old: ov, New: nv})
		}
	}
	for k, ov := range oldM {
		if _, ok := newM[k]; !ok {
			out = append(out, Change{Key: k, Type: "deleted", Old: ov})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out
}

// Render turns namespace content into its file form, e.g. for the
// /raw client endpoint or for downloading.
func Render(format string, items map[string]string) string {
	if IsDocument(format) {
		return items[ContentKey]
	}
	keys := make([]string, 0, len(items))
	for k := range items {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	for _, k := range keys {
		b.WriteString(k)
		b.WriteString(" = ")
		b.WriteString(escapeProp(items[k]))
		b.WriteByte('\n')
	}
	return b.String()
}

func escapeProp(v string) string {
	r := strings.NewReplacer("\\", "\\\\", "\n", "\\n", "\r", "\\r", "\t", "\\t")
	v = r.Replace(v)
	// keep leading/trailing spaces, which a properties parser would trim
	lead := len(v) - len(strings.TrimLeft(v, " "))
	if lead == len(v) {
		return strings.Repeat(`\u0020`, lead)
	}
	trail := len(v) - len(strings.TrimRight(v, " "))
	return strings.Repeat(`\u0020`, lead) + v[lead:len(v)-trail] + strings.Repeat(`\u0020`, trail)
}

// ParseProperties parses a properties text block (used by text edit mode
// and import). Comments start with # or !. Supports "=", ":" separators
// and the escapes produced by Render.
func ParseProperties(text string) (map[string]string, []Issue) {
	out := map[string]string{}
	var issues []Issue
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	for i := 0; i < len(lines); i++ {
		line := strings.TrimSpace(lines[i])
		for strings.HasSuffix(line, "\\") && !strings.HasSuffix(line, "\\\\") && i+1 < len(lines) {
			i++
			line = line[:len(line)-1] + strings.TrimSpace(lines[i])
		}
		if line == "" || line[0] == '#' || line[0] == '!' {
			continue
		}
		idx := strings.IndexAny(line, "=:")
		if idx <= 0 {
			issues = append(issues, Issue{Path: fmt.Sprintf("第 %d 行", i+1), Message: "缺少 = 或 :"})
			continue
		}
		k := strings.TrimSpace(line[:idx])
		v := strings.TrimSpace(line[idx+1:])
		if _, dup := out[k]; dup {
			issues = append(issues, Issue{Path: k, Message: "key 重复"})
		}
		out[k] = unescapeProp(v)
	}
	return out, issues
}

func unescapeProp(v string) string {
	var b strings.Builder
	for i := 0; i < len(v); i++ {
		if v[i] == '\\' && i+1 < len(v) {
			i++
			switch v[i] {
			case 'n':
				b.WriteByte('\n')
			case 'r':
				b.WriteByte('\r')
			case 't':
				b.WriteByte('\t')
			case 'u':
				if i+4 < len(v) {
					if n, err := strconv.ParseUint(v[i+1:i+5], 16, 32); err == nil {
						b.WriteRune(rune(n))
						i += 4
						break
					}
				}
				b.WriteByte('u')
			default:
				b.WriteByte(v[i])
			}
			continue
		}
		b.WriteByte(v[i])
	}
	return b.String()
}
