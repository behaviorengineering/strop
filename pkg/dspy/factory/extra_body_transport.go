package factory

import (
	"encoding/json"
	"fmt"
	"net/http"
)

// extraBodyRoundTripper merges provider extra_body into chat completion JSON.
// Existing request keys win (shallow merge).
type extraBodyRoundTripper struct {
	base  http.RoundTripper
	extra map[string]any
}

func configureExtraBodyTransport(llm httpClientGetter, extra map[string]any) error {
	if llm == nil {
		return fmt.Errorf("LLM is nil")
	}
	if len(extra) == 0 {
		return nil
	}

	client := llm.GetHTTPClient()
	if client == nil {
		return fmt.Errorf("LLM HTTP client is nil")
	}

	cloned, err := cloneJSONMap(extra)
	if err != nil {
		return fmt.Errorf("clone extra_body: %w", err)
	}

	client.Transport = extraBodyRoundTripper{base: client.Transport, extra: cloned}
	return nil
}

func (t extraBodyRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	if len(t.extra) == 0 {
		if req == nil {
			return nil, fmt.Errorf("HTTP request is nil")
		}
		return roundTripBase(t.base, req)
	}
	return rewriteChatJSON(req, t.base, func(payload map[string]any) error {
		for key, value := range t.extra {
			if _, exists := payload[key]; exists {
				continue
			}
			payload[key] = value
		}
		return nil
	})
}

func cloneJSONMap(in map[string]any) (map[string]any, error) {
	if len(in) == 0 {
		return nil, nil
	}
	raw, err := json.Marshal(in)
	if err != nil {
		return nil, err
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	return out, nil
}
