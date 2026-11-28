package factory

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
)

func rewriteChatJSON(req *http.Request, base http.RoundTripper, mutate func(map[string]any) error) (*http.Response, error) {
	if req == nil {
		return nil, fmt.Errorf("HTTP request is nil")
	}
	if req.Body == nil || !strings.HasSuffix(req.URL.Path, "/chat/completions") {
		return roundTripBase(base, req)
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
	if err := mutate(payload); err != nil {
		return nil, err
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
	return roundTripBase(base, updatedReq)
}

func httpClientOf(llm httpClientGetter) (*http.Client, error) {
	if llm == nil {
		return nil, fmt.Errorf("LLM is nil")
	}
	client := llm.GetHTTPClient()
	if client == nil {
		return nil, fmt.Errorf("LLM HTTP client is nil")
	}
	return client, nil
}

func roundTripBase(base http.RoundTripper, req *http.Request) (*http.Response, error) {
	if base == nil {
		base = http.DefaultTransport
	}
	return base.RoundTrip(req)
}
