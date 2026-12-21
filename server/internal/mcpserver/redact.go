package mcpserver

import (
	"fmt"
	"regexp"
	"strings"
)

// Mask is what a hidden value reads as. It matches the server's own mask
// for items flagged as secret.
const Mask = "••••••"

// DefaultSensitiveKeys matches key names whose values are hidden even when
// the item is not flagged as secret in Dbollo. It is an RE2 fragment, matched
// case-insensitively anywhere in the key name.
const DefaultSensitiveKeys = `passw(?:or)?d|pwd|passphrase|secret|token|credential|private[-_.]?key|access[-_.]?key|api[-_.]?key|signing[-_.]?key|encrypt(?:ion)?[-_.]?key`

// Redactor hides sensitive values in what Dbollo returns.
//
// Dbollo itself already replaces the value of every item flagged as secret
// with a mask before it leaves the server, and the MCP server never calls the
// endpoint that reveals one. The Redactor adds a second, best-effort layer for
// values that were never flagged: it hides values whose key name looks
// sensitive (password, token, secret, ...), the same keys inside YAML, JSON,
// XML and properties text, query-string style key=value pairs, and the
// password part of URLs such as mysql://user:pass@host.
type Redactor struct {
	name   *regexp.Regexp // nil: masking by key name is off
	line   *regexp.Regexp // key: value / key=value at the start of a line
	jsonKV *regexp.Regexp // "key": value inside JSON text
	inline *regexp.Regexp // key=value after ? & ; or whitespace
	xml    *regexp.Regexp // <key>value</key>
}

var urlUserinfo = regexp.MustCompile(`([A-Za-z][A-Za-z0-9+.\-]*://[^\s:/@"']*:)([^\s@/"']+)(@)`)

// NewRedactor builds a redactor. pattern is an RE2 fragment matched against
// key names; "" uses DefaultSensitiveKeys and "off" turns name-based masking
// off (URL passwords are still hidden).
func NewRedactor(pattern string) (*Redactor, error) {
	pattern = strings.TrimSpace(pattern)
	if pattern == "" {
		pattern = DefaultSensitiveKeys
	}
	if strings.EqualFold(pattern, "off") || strings.EqualFold(pattern, "none") {
		return &Redactor{}, nil
	}
	name, err := regexp.Compile(`(?i)(?:` + pattern + `)`)
	if err != nil {
		return nil, fmt.Errorf("--redact-keys 不是合法的正则：%w", err)
	}
	k := `(?:` + pattern + `)`
	return &Redactor{
		name:   name,
		line:   regexp.MustCompile(`(?im)^([ \t]*(?:-[ \t]+)?["']?[\w.\-\[\]/]*` + k + `[\w.\-\[\]/]*["']?[ \t]*[:=][ \t]*)([^\r\n]*?)([ \t]*,?[ \t]*\r?)$`),
		jsonKV: regexp.MustCompile(`(?i)("[^"\n]*` + k + `[^"\n]*"\s*:\s*)("(?:[^"\\\n]|\\.)*"|[\w.+\-]+)`),
		inline: regexp.MustCompile(`(?i)((?:^|[?&;\s])[\w.\-]*` + k + `[\w.\-]*[ \t]*=[ \t]*)([^&;\s"'<>]+)`),
		xml:    regexp.MustCompile(`(?i)(<[\w.\-:]*` + k + `[\w.\-:]*(?:\s[^<>]*)?>)([^<]+)(</[\w.\-:]+>)`),
	}, nil
}

// SensitiveKey reports whether a key name looks sensitive.
func (r *Redactor) SensitiveKey(k string) bool { return r.name != nil && r.name.MatchString(k) }

// keep reports whether a value is safe to show under a sensitive-looking
// name: empty, already masked, a boolean, a small number (max_tokens=4096,
// token-ttl=30) or a ${PLACEHOLDER} that points elsewhere.
func keep(v string) bool {
	t := strings.Trim(strings.TrimSpace(v), `"'`)
	switch strings.ToLower(t) {
	case "", "true", "false", "null", "~", Mask:
		return true
	}
	if strings.HasPrefix(t, "${") && strings.HasSuffix(t, "}") && !strings.Contains(t[2:], "${") {
		return true
	}
	if len(t) <= 6 {
		digits := true
		for _, c := range t {
			if c < '0' || c > '9' {
				digits = false
				break
			}
		}
		if digits {
			return true
		}
	}
	return false
}

// valueFields are the fields that carry an item's value in Dbollo's answers
// (items, diffs, comparisons, search hits, audit details).
var valueFields = []string{"value", "old", "new", "left", "right"}

// JSON walks a decoded JSON value (maps, slices, strings) and returns it
// with sensitive values hidden. It changes v in place.
func (r *Redactor) JSON(v any) any {
	switch x := v.(type) {
	case map[string]any:
		if k, ok := x["key"].(string); ok && r.SensitiveKey(k) {
			for _, f := range valueFields {
				if s, ok := x[f].(string); ok && !keep(s) {
					x[f] = Mask
				}
			}
		}
		for k, val := range x {
			if s, ok := val.(string); ok {
				if k != "key" && r.SensitiveKey(k) && !keep(s) {
					x[k] = Mask
					continue
				}
				x[k] = r.Text(s)
				continue
			}
			x[k] = r.JSON(val)
		}
		return x
	case []any:
		for i := range x {
			x[i] = r.JSON(x[i])
		}
		return x
	case string:
		return r.Text(x)
	}
	return v
}

// Text hides sensitive values inside free text: config files in YAML, JSON,
// XML or properties format, connection strings and query strings.
func (r *Redactor) Text(s string) string {
	if s == "" || s == Mask {
		return s
	}
	if strings.Contains(s, "://") {
		s = urlUserinfo.ReplaceAllString(s, "${1}"+Mask+"${3}")
	}
	if r.name == nil || !r.name.MatchString(s) {
		return s
	}
	s = r.jsonKV.ReplaceAllStringFunc(s, func(m string) string {
		sub := r.jsonKV.FindStringSubmatch(m)
		if keep(sub[2]) || strings.HasPrefix(sub[2], "{") || strings.HasPrefix(sub[2], "[") {
			return m
		}
		return sub[1] + `"` + Mask + `"`
	})
	// key: value lines only in multi-line text (config files); a one-line
	// value such as "token:ci-bot" (an audit actor) is not a key/value pair
	if strings.Contains(s, "\n") {
		s = r.lines(s)
	}
	s = r.inline.ReplaceAllStringFunc(s, func(m string) string {
		sub := r.inline.FindStringSubmatch(m)
		if keep(sub[2]) {
			return m
		}
		return sub[1] + Mask
	})
	s = r.xml.ReplaceAllStringFunc(s, func(m string) string {
		sub := r.xml.FindStringSubmatch(m)
		if keep(sub[2]) {
			return m
		}
		return sub[1] + Mask + sub[3]
	})
	return s
}

// lines hides values of sensitive keys at the start of lines (properties,
// YAML, pretty-printed JSON).
func (r *Redactor) lines(s string) string {
	return r.line.ReplaceAllStringFunc(s, func(m string) string {
		sub := r.line.FindStringSubmatch(m)
		v := strings.TrimSpace(sub[2])
		// nested blocks (YAML "key:" / "key: |", JSON "key": {) keep their shape
		if keep(v) || v == "|" || v == ">" || strings.HasPrefix(v, "|") || strings.HasPrefix(v, ">") ||
			strings.HasPrefix(v, "{") || strings.HasPrefix(v, "[") || strings.HasPrefix(v, "&") || strings.HasPrefix(v, "*") || strings.HasPrefix(v, "#") {
			return m
		}
		if strings.HasPrefix(v, `"`) {
			return sub[1] + `"` + Mask + `"` + sub[3]
		}
		if strings.HasPrefix(v, `'`) {
			return sub[1] + `'` + Mask + `'` + sub[3]
		}
		return sub[1] + Mask + sub[3]
	})
}
