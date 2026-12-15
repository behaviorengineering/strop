package jev

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/XiaoConstantine/dspy-go/pkg/experimental/typesafe"
)

func TestNewTypesafeClient_usesTheGivenRetryPolicy(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusTooManyRequests)
		if _, err := w.Write([]byte(`{"error":{"message":"max active sequences","type":"rate_limited","code":"429"}}`)); err != nil {
			t.Errorf("write 429 body: %v", err)
		}
	}))
	defer server.Close()

	retry := typesafe.RetryPolicy{MaxRetries: 4, BackoffInitial: time.Millisecond, BackoffMax: time.Millisecond}
	client, err := newTypesafeClient(Options{
		BaseURL: server.URL, APIKey: "test", Model: "decider", Timeout: time.Second, Retry: &retry,
	})
	require.NoError(t, err)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, err = client.SystemOne(ctx, typesafe.SystemOneRequest{
		State:     map[string]any{"text": "x"},
		Questions: map[string]typesafe.Question{"q": typesafe.NoulQuestion{Instructions: "Is it?"}},
	})

	require.Error(t, err)
	assert.Equal(t, retry.MaxRetries+1, int(calls.Load()))
}
