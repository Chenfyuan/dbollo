package formats

import (
	"bytes"
	"encoding/json"
	"strings"

	"gopkg.in/yaml.v3"
)

// Merge lays an override document over a base document of the same
// format, as used by public namespaces: objects merge key by key (deeply),
// anything else in the override replaces the base value, and arrays are
// replaced whole. An empty side yields the other unchanged. For text the
// override wins whenever it is not blank.
func Merge(format, base, over string) (string, error) {
	if strings.TrimSpace(over) == "" {
		return base, nil
	}
	if strings.TrimSpace(base) == "" {
		return over, nil
	}
	switch Base(format) {
	case JSON:
		var a, b any
		if err := decodeJSON(base, &a); err != nil {
			return "", err
		}
		if err := decodeJSON(over, &b); err != nil {
			return "", err
		}
		var buf bytes.Buffer
		enc := json.NewEncoder(&buf)
		enc.SetEscapeHTML(false)
		enc.SetIndent("", "  ")
		if err := enc.Encode(mergeValues(a, b)); err != nil {
			return "", err
		}
		return buf.String(), nil
	case YAML:
		var a, b yaml.Node
		if err := yaml.Unmarshal([]byte(base), &a); err != nil {
			return "", err
		}
		if err := yaml.Unmarshal([]byte(over), &b); err != nil {
			return "", err
		}
		if len(a.Content) == 0 {
			return over, nil
		}
		if len(b.Content) == 0 {
			return base, nil
		}
		a.Content[0] = mergeNodes(a.Content[0], b.Content[0])
		var buf bytes.Buffer
		enc := yaml.NewEncoder(&buf)
		enc.SetIndent(2)
		if err := enc.Encode(&a); err != nil {
			return "", err
		}
		enc.Close()
		return buf.String(), nil
	default:
		return over, nil
	}
}

// MergeItems lays override items over base items: per key for properties,
// Merge on the document body otherwise.
func MergeItems(format string, base, over map[string]string) (map[string]string, error) {
	out := map[string]string{}
	if !IsDocument(format) {
		for k, v := range base {
			out[k] = v
		}
		for k, v := range over {
			out[k] = v
		}
		return out, nil
	}
	_, hb := base[ContentKey]
	_, ho := over[ContentKey]
	if !hb && !ho {
		return out, nil
	}
	m, err := Merge(format, base[ContentKey], over[ContentKey])
	if err != nil {
		return nil, err
	}
	out[ContentKey] = m
	return out, nil
}

func decodeJSON(s string, v *any) error {
	dec := json.NewDecoder(strings.NewReader(s))
	dec.UseNumber()
	return dec.Decode(v)
}

func mergeValues(a, b any) any {
	am, ok1 := a.(map[string]any)
	bm, ok2 := b.(map[string]any)
	if !ok1 || !ok2 {
		return b
	}
	out := make(map[string]any, len(am)+len(bm))
	for k, v := range am {
		out[k] = v
	}
	for k, v := range bm {
		if old, ok := out[k]; ok {
			out[k] = mergeValues(old, v)
		} else {
			out[k] = v
		}
	}
	return out
}

// mergeNodes merges YAML mappings keeping the base's key order and
// comments; keys new in the override are appended.
func mergeNodes(a, b *yaml.Node) *yaml.Node {
	if a.Kind != yaml.MappingNode || b.Kind != yaml.MappingNode {
		return b
	}
	for i := 0; i+1 < len(b.Content); i += 2 {
		k, v := b.Content[i], b.Content[i+1]
		found := false
		for j := 0; j+1 < len(a.Content); j += 2 {
			if a.Content[j].Value == k.Value {
				a.Content[j+1] = mergeNodes(a.Content[j+1], v)
				found = true
				break
			}
		}
		if !found {
			a.Content = append(a.Content, k, v)
		}
	}
	return a
}
