package core

import (
	"net/http"
	"regexp"
)

// agentWrites are the only writes an mcp:draft token may make: draft items,
// the draft text, discarding the draft and submitting it for approval, plus
// the stateless schema check. Paths are matched escaped, so a key with a
// "/" (sent as %2F) stays one segment.
var agentWrites = []struct {
	method string
	path   *regexp.Regexp
}{
	{http.MethodPut, regexp.MustCompile(`^/api/apps/[^/]+/envs/[^/]+/clusters/[^/]+/namespaces/[^/]+/items/[^/]+$`)},
	{http.MethodDelete, regexp.MustCompile(`^/api/apps/[^/]+/envs/[^/]+/clusters/[^/]+/namespaces/[^/]+/items/[^/]+$`)},
	{http.MethodPut, regexp.MustCompile(`^/api/apps/[^/]+/envs/[^/]+/clusters/[^/]+/namespaces/[^/]+/items$`)},
	{http.MethodPut, regexp.MustCompile(`^/api/apps/[^/]+/envs/[^/]+/clusters/[^/]+/namespaces/[^/]+/text$`)},
	{http.MethodPost, regexp.MustCompile(`^/api/apps/[^/]+/envs/[^/]+/clusters/[^/]+/namespaces/[^/]+/discard$`)},
	{http.MethodPost, regexp.MustCompile(`^/api/apps/[^/]+/envs/[^/]+/clusters/[^/]+/namespaces/[^/]+/publish$`)},
	{http.MethodPost, regexp.MustCompile(`^/api/schema/check$`)},
}

// AgentWriteAllowed reports whether an mcp:draft token may send this
// request. Reads are always allowed (the usual permission checks and secret
// masking still apply); everything that publishes, approves, rolls back,
// changes gray releases, tags, settings, members, tokens or controls, or
// exports secrets, is refused here before it reaches the service.
func AgentWriteAllowed(method, escapedPath string) bool {
	if method == http.MethodGet || method == http.MethodHead {
		return true
	}
	for _, w := range agentWrites {
		if w.method == method && w.path.MatchString(escapedPath) {
			return true
		}
	}
	return false
}
