package factory

import (
	"fmt"
	"net/http"
	"time"

	"github.com/XiaoConstantine/dspy-go/pkg/core"

	stropdspy "github.com/behaviorengineering/strop/pkg/dspy"
)

const (
	// paramHTTPClient is the dspy-go provider parameter that carries a ready HTTP client.
	paramHTTPClient = "http_client"
	// defaultHTTPTimeout is dspy-go's own timeout for a client with none set.
	defaultHTTPTimeout = 60 * time.Second
)

// checkRequestSettings refuses settings that would never reach a request.
// Without a base_url the OpenAI provider uses the Responses API, and strop only
// adds these settings to chat completions.
func checkRequestSettings(provider stropdspy.ProviderConfig) error {
	chat := provider.APISchema == apiSchemaOpenAI && provider.BaseURL != ""
	if provider.Thinking && !chat {
		return fmt.Errorf("thinking mode requires an OpenAI-compatible provider with a base_url")
	}
	if len(provider.ExtraBody) > 0 && !chat {
		return fmt.Errorf("extra_body requires an OpenAI-compatible provider with a base_url")
	}
	return nil
}

// newHTTPClient builds the client a model sends its requests with. The client
// must be complete before the model is created: the model keeps its own copy,
// so a transport set afterwards is never used.
func (f *LLMFactory) newHTTPClient(provider stropdspy.ProviderConfig, timeout time.Duration) (*http.Client, error) {
	if timeout <= 0 {
		timeout = defaultHTTPTimeout
	}
	client := &http.Client{Timeout: timeout, Transport: core.DefaultTransportConfig().ToTransport()}
	if provider.Thinking {
		client.Transport = thinkingRoundTripper{base: client.Transport}
	}
	if len(provider.ExtraBody) > 0 {
		extra, err := cloneJSONMap(provider.ExtraBody)
		if err != nil {
			return nil, fmt.Errorf("clone extra_body: %w", err)
		}
		client.Transport = extraBodyRoundTripper{base: client.Transport, extra: extra}
	}
	f.instrumentHTTPClient(client)
	return client, nil
}

// instrumentHTTPClient adds the retry policy and the host's instrumentation.
func (f *LLMFactory) instrumentHTTPClient(client *http.Client) {
	wrapHTTPClientRetry(client, f.retryConfig)
	if f.instrumentHTTP != nil {
		f.instrumentHTTP(client)
	}
}
