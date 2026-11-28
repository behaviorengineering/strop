package factory

import "net/http"

// thinkingRoundTripper adds OpenAI reasoning.effort to chat completion requests.
type thinkingRoundTripper struct {
	base http.RoundTripper
}

func configureThinkingTransport(llm httpClientGetter) error {
	client, err := httpClientOf(llm)
	if err != nil {
		return err
	}
	client.Transport = thinkingRoundTripper{base: client.Transport}
	return nil
}

func (t thinkingRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	return rewriteChatJSON(req, t.base, func(payload map[string]any) error {
		reasoning, _ := payload["reasoning"].(map[string]any)
		if reasoning == nil {
			reasoning = map[string]any{}
		}
		reasoning["effort"] = "high"
		payload["reasoning"] = reasoning
		return nil
	})
}
