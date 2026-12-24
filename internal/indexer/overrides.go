package indexer

import (
	"encoding/json"
	"fmt"
	"strings"
)

type ChatOverrides map[string]json.RawMessage

// ParseChatOverrides accepts a blank field to restore the provider defaults.
func ParseChatOverrides(raw string) (ChatOverrides, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	var params ChatOverrides
	if json.Unmarshal([]byte(raw), &params) != nil || params == nil {
		return nil, fmt.Errorf("expected a JSON object")
	}
	for _, k := range []string{"model", "messages", "stream"} {
		if _, ok := params[k]; ok {
			return nil, fmt.Errorf("%s is managed by BCE", k)
		}
	}
	if params["max_tokens"] != nil && params["max_completion_tokens"] != nil {
		return nil, fmt.Errorf("choose either max_tokens or max_completion_tokens")
	}
	return params, nil
}

func (p ChatOverrides) controlsThinking() bool {
	return p["reasoning_effort"] != nil || p["reasoning"] != nil || p["enable_thinking"] != nil || p["chat_template_kwargs"] != nil
}

// Apply last on each attempt. A top-level null removes a provider default.
func (p ChatOverrides) apply(body map[string]any) {
	if p["max_completion_tokens"] != nil {
		delete(body, "max_tokens")
	}
	for k, v := range p {
		if string(v) == "null" {
			delete(body, k)
		} else {
			body[k] = v
		}
	}
}
