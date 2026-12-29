package facade

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"

	"github.com/XiaoConstantine/dspy-go/pkg/experimental/decide"
	"github.com/XiaoConstantine/dspy-go/pkg/experimental/typesafe"
)

const maxRequestBytes = 8 << 20

// Handler serves client as the System One endpoint, POST /v1/systemone. The
// host picks the path. Handler checks no credentials and returns the model's
// error text, so serve it only to callers the host trusts.
func Handler(client decide.SystemOneClient) http.Handler {
	if isNil(client) {
		panic("facade: client is required")
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			writeError(w, http.StatusMethodNotAllowed, errors.New("use POST"))
			return
		}
		request, err := decodeRequest(http.MaxBytesReader(w, r.Body, maxRequestBytes))
		if err != nil {
			writeError(w, http.StatusBadRequest, err)
			return
		}
		response, err := client.SystemOne(r.Context(), request)
		switch {
		case errors.Is(err, ErrInvalidRequest):
			writeError(w, http.StatusBadRequest, err)
		case err != nil:
			writeError(w, http.StatusBadGateway, err)
		default:
			writeJSON(w, http.StatusOK, response)
		}
	})
}

func decodeRequest(body io.Reader) (typesafe.SystemOneRequest, error) {
	var wire struct {
		State     any                        `json:"state"`
		Model     string                     `json:"model"`
		Questions map[string]json.RawMessage `json:"questions"`
	}
	if err := json.NewDecoder(body).Decode(&wire); err != nil {
		return typesafe.SystemOneRequest{}, fmt.Errorf("request is not valid JSON: %w", err)
	}
	request := typesafe.SystemOneRequest{
		State: wire.State, Model: wire.Model,
		Questions: make(map[string]typesafe.Question, len(wire.Questions)),
	}
	for name, raw := range wire.Questions {
		q, err := decodeQuestion(raw)
		if err != nil {
			return typesafe.SystemOneRequest{}, fmt.Errorf("question %q: %w", name, err)
		}
		request.Questions[name] = q
	}
	return request, nil
}

func decodeQuestion(raw json.RawMessage) (typesafe.Question, error) {
	var header struct {
		Type typesafe.QuestionType `json:"type"`
	}
	if err := json.Unmarshal(raw, &header); err != nil {
		return nil, err
	}
	switch header.Type {
	case typesafe.QuestionTypeNoul:
		return decodeAs[typesafe.NoulQuestion](raw)
	case typesafe.QuestionTypeChoice:
		return decodeAs[typesafe.ChoiceQuestion](raw)
	case typesafe.QuestionTypeScore:
		return decodeAs[typesafe.ScoreQuestion](raw)
	default:
		return nil, fmt.Errorf("type %q is not supported", header.Type)
	}
}

func decodeAs[T typesafe.Question](raw json.RawMessage) (typesafe.Question, error) {
	var q T
	if err := json.Unmarshal(raw, &q); err != nil {
		return nil, err
	}
	return q, nil
}

func writeError(w http.ResponseWriter, status int, err error) {
	writeJSON(w, status, map[string]any{"error": map[string]string{"message": err.Error()}})
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	body, err := json.Marshal(value)
	if err != nil {
		http.Error(w, "could not write the reply", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(body) // The caller has gone; nothing is left to tell it.
}
