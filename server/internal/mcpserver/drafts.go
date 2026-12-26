package mcpserver

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Draft tools (2.0, roadmap item M3). They are registered only when the
// server is started with --drafts, and are meant for an mcp:draft token,
// which Dbollo limits to exactly these writes: it never publishes, approves
// or reveals secrets for such a token, whatever the client sends.

type setItemArgs struct {
	Scope
	Key     string  `json:"key,omitempty" jsonschema:"configuration key; omit for json, yaml, text and model-route namespaces, whose whole document is one value"`
	Value   *string `json:"value,omitempty" jsonschema:"new value (the whole document for document namespaces); required unless only the comment changes on an existing key"`
	Comment string  `json:"comment,omitempty" jsonschema:"what the key is for; kept as is when omitted on an existing key"`
	Secret  bool    `json:"secret,omitempty" jsonschema:"store the value encrypted (passwords, API keys); you cannot read secret values back"`
}

type deleteItemArgs struct {
	Scope
	Key string `json:"key" jsonschema:"configuration key to remove from the draft"`
}

type submitArgs struct {
	Scope
	Title       string `json:"title" jsonschema:"short title of the change, shown to the reviewer"`
	Description string `json:"description,omitempty" jsonschema:"why the change is needed and how it was checked"`
}

var (
	openWorld = false
	notIdem   = false
)

func draftAnnot(title string, destructive bool) *mcp.ToolAnnotations {
	return &mcp.ToolAnnotations{Title: title, ReadOnlyHint: false, DestructiveHint: &destructive, IdempotentHint: true, OpenWorldHint: &openWorld}
}

// DraftToolNames lists the tools --drafts adds.
var DraftToolNames = []string{"set_draft_item", "delete_draft_item", "discard_draft", "submit_change_request"}

func (s *Server) addDraftTools(srv *mcp.Server) {
	mcp.AddTool(srv, &mcp.Tool{Name: "set_draft_item", Annotations: draftAnnot("Edit draft", false),
		Description: "Set one key in the unpublished draft of a namespace (for json, yaml, text and model-route namespaces, replace the whole document). Nothing reaches clients until a person approves the change request you submit with submit_change_request. Check get_config afterwards for validation issues."},
		func(ctx context.Context, req *mcp.CallToolRequest, in setItemArgs) (*mcp.CallToolResult, any, error) {
			p, err := in.path()
			if err != nil {
				return nil, nil, err
			}
			key := strings.TrimSpace(in.Key)
			if key == "" {
				key = "content"
			}
			body := map[string]any{"value": in.Value, "secret": in.Secret}
			if in.Comment != "" {
				body["comment"] = in.Comment
			} else if cur, err := s.currentComment(ctx, req, p, key); err == nil {
				body["comment"] = cur
			}
			if in.Value == nil && !in.Secret {
				// keep a secret's flag when only the comment changes
				if sec, err := s.isSecretItem(ctx, req, p, key); err == nil && sec {
					body["secret"] = true
				}
			}
			return s.write(ctx, req, http.MethodPut, p+"/items/"+seg(key), body)
		})

	mcp.AddTool(srv, &mcp.Tool{Name: "delete_draft_item", Annotations: draftAnnot("Delete draft key", true),
		Description: "Remove one key from the unpublished draft. It disappears for clients only after a person approves the change request."},
		func(ctx context.Context, req *mcp.CallToolRequest, in deleteItemArgs) (*mcp.CallToolResult, any, error) {
			p, err := in.path()
			if err != nil {
				return nil, nil, err
			}
			if strings.TrimSpace(in.Key) == "" {
				return nil, nil, errors.New("key 必填")
			}
			return s.write(ctx, req, http.MethodDelete, p+"/items/"+seg(in.Key), nil)
		})

	mcp.AddTool(srv, &mcp.Tool{Name: "discard_draft", Annotations: draftAnnot("Discard draft", true),
		Description: "Throw away every unpublished edit of a namespace, resetting the draft to what clients get now. Use it to undo your own edits before submitting; it also drops edits other people made to the same draft, so check get_config first."},
		func(ctx context.Context, req *mcp.CallToolRequest, in Scope) (*mcp.CallToolResult, any, error) {
			p, err := in.path()
			if err != nil {
				return nil, nil, err
			}
			return s.write(ctx, req, http.MethodPost, p+"/discard", map[string]any{})
		})

	mcp.AddTool(srv, &mcp.Tool{Name: "submit_change_request", Annotations: draftAnnot("Submit for approval", false),
		Description: "Submit the current draft of a namespace as a change request (发布申请). A person must approve it in the Dbollo console before anything is released; you cannot approve it yourself. Returns the request id and the changes it contains. Fails when the draft has validation issues, nothing changed, or another request is already open."},
		func(ctx context.Context, req *mcp.CallToolRequest, in submitArgs) (*mcp.CallToolResult, any, error) {
			p, err := in.path()
			if err != nil {
				return nil, nil, err
			}
			if strings.TrimSpace(in.Title) == "" {
				return nil, nil, errors.New("title 必填，写清楚改了什么")
			}
			return s.write(ctx, req, http.MethodPost, p+"/publish", map[string]any{"title": in.Title, "comment": in.Description})
		})
}

func (s *Server) write(ctx context.Context, req *mcp.CallToolRequest, method, path string, body any) (*mcp.CallToolResult, any, error) {
	d, err := s.client(req)
	if err != nil {
		return nil, nil, err
	}
	var out any
	if err := d.Write(ctx, method, path, body, &out); err != nil {
		return nil, nil, err
	}
	return s.result(out)
}

// currentComment keeps an item's comment when the agent did not give one.
func (s *Server) currentComment(ctx context.Context, req *mcp.CallToolRequest, nsPath, key string) (string, error) {
	it, err := s.draftItem(ctx, req, nsPath, key)
	if err != nil || it == nil {
		return "", err
	}
	c, _ := it["comment"].(string)
	return c, nil
}

func (s *Server) isSecretItem(ctx context.Context, req *mcp.CallToolRequest, nsPath, key string) (bool, error) {
	it, err := s.draftItem(ctx, req, nsPath, key)
	if err != nil || it == nil {
		return false, err
	}
	b, _ := it["secret"].(bool)
	return b, nil
}

func (s *Server) draftItem(ctx context.Context, req *mcp.CallToolRequest, nsPath, key string) (map[string]any, error) {
	d, err := s.client(req)
	if err != nil {
		return nil, err
	}
	var st struct {
		Items []map[string]any `json:"items"`
	}
	if err := d.Get(ctx, nsPath, nil, &st); err != nil {
		return nil, err
	}
	for _, it := range st.Items {
		if k, _ := it["key"].(string); k == key {
			return it, nil
		}
	}
	return nil, nil
}
