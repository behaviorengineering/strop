package factory

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/XiaoConstantine/dspy-go/pkg/interceptors"
	"github.com/failsafe-go/failsafe-go"
	"github.com/failsafe-go/failsafe-go/retrypolicy"
)

type retryTransport struct {
	base     http.RoundTripper
	attempts int
	delay    time.Duration
}

func wrapHTTPClientRetry(client *http.Client, cfg *interceptors.RetryConfig) {
	if client == nil {
		return
	}
	attempts := 2
	delay := 2 * time.Second
	if cfg != nil {
		if cfg.MaxAttempts > 0 {
			attempts = cfg.MaxAttempts
		}
		if cfg.Delay > 0 {
			delay = cfg.Delay
		}
	}
	base := client.Transport
	if base == nil {
		base = http.DefaultTransport
	}
	client.Transport = &retryTransport{base: base, attempts: attempts, delay: delay}
}

func (t *retryTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if t == nil || t.base == nil {
		return nil, errors.New("retry transport: nil base")
	}
	body, err := readAndCloneBody(req)
	if err != nil {
		return nil, err
	}
	// The last failure is returned as it came, so the caller still sees the
	// server's status and message.
	policy := retrypolicy.NewBuilder[*http.Response]().
		HandleIf(func(resp *http.Response, err error) bool {
			return err != nil || (resp != nil && retryableStatus(resp.StatusCode))
		}).
		OnRetry(func(e failsafe.ExecutionEvent[*http.Response]) {
			if resp := e.LastResult(); resp != nil {
				_ = resp.Body.Close()
			}
		}).
		WithMaxAttempts(t.attempts).
		WithDelay(t.delay).
		ReturnLastFailure().
		Build()
	return failsafe.With(policy).
		WithContext(req.Context()).
		Get(func() (*http.Response, error) {
			return t.base.RoundTrip(cloneRequest(req, body))
		})
}

// retryableStatus reports whether a status is worth another attempt.
func retryableStatus(code int) bool {
	return code == http.StatusTooManyRequests || code >= http.StatusInternalServerError
}

func readAndCloneBody(req *http.Request) ([]byte, error) {
	if req == nil || req.Body == nil {
		return nil, nil
	}
	data, err := io.ReadAll(req.Body)
	if err != nil {
		return nil, err
	}
	req.Body = io.NopCloser(bytes.NewReader(data))
	return data, nil
}

func cloneRequest(req *http.Request, body []byte) *http.Request {
	cloned := req.Clone(req.Context())
	if len(body) > 0 {
		cloned.Body = io.NopCloser(bytes.NewReader(body))
		cloned.GetBody = func() (io.ReadCloser, error) {
			return io.NopCloser(bytes.NewReader(body)), nil
		}
	}
	return cloned
}
