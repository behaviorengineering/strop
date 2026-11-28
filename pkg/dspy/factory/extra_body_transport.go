package factory

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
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
	if req == nil {
		return nil, fmt.Errorf("HTTP request is nil")
	}
	if len(t.extra) == 0 || req.Body == nil || !strings.HasSuffix(req.URL.Path, "/chat/completions") {
		return t.roundTrip(req)
	}

	body, err := io.ReadAll(req.Body)
	closeErr := req.Body.Close()
	if err != nil {
		return nil, fmt.Errorf("read chat completion request: %w", err)
	}
	if closeErr != nil {
		return nil, fmt.Errorf("close chat completion request: %w", closeErr)
	}

	var payload map[string]any
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, fmt.Errorf("decode chat completion request: %w", err)
	}
	if payload == nil {
		payload = map[string]any{}
	}
	for key, value := range t.extra {
		if _, exists := payload[key]; exists {
			continue
		}
		payload[key] = value
	}

	updatedBody, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("encode chat completion request: %w", err)
	}

	updatedReq := req.Clone(req.Context())
	updatedReq.Body = io.NopCloser(bytes.NewReader(updatedBody))
	updatedReq.ContentLength = int64(len(updatedBody))
	updatedReq.GetBody = func() (io.ReadCloser, error) {
		return io.NopCloser(bytes.NewReader(updatedBody)), nil
	}

	return t.roundTrip(updatedReq)
}

func (t extraBodyRoundTripper) roundTrip(req *http.Request) (*http.Response, error) {
	base := t.base
	if base == nil {
		base = http.DefaultTransport
	}
	return base.RoundTrip(req)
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
