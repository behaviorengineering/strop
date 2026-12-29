package facade_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/behaviorengineering/strop/pkg/evaluation/criteria"
	"github.com/behaviorengineering/strop/pkg/evaluation/scoring"
	"github.com/behaviorengineering/strop/pkg/evaluation/scoring/jev"
	"github.com/behaviorengineering/strop/pkg/evaluation/scoring/jev/facade"

	"github.com/XiaoConstantine/dspy-go/pkg/core"
	"github.com/XiaoConstantine/dspy-go/pkg/experimental/typesafe"
)

// scriptedModel gives its replies in order and keeps the prompts it was sent.
type scriptedModel struct {
	replies []string
	err     error
	prompts []string
}

func (*scriptedModel) ModelID() string { return "test/chat" }

func (m *scriptedModel) Generate(_ context.Context, prompt string, _ ...core.GenerateOption) (*core.LLMResponse, error) {
	m.prompts = append(m.prompts, prompt)
	if m.err != nil {
		return nil, m.err
	}
	reply := m.replies[len(m.prompts)-1]
	return &core.LLMResponse{Content: reply, Usage: &core.TokenInfo{PromptTokens: 10, CompletionTokens: 3}}, nil
}

func threeKinds() typesafe.SystemOneRequest {
	return typesafe.SystemOneRequest{
		State: "The shop opens at <nine>.",
		Questions: map[string]typesafe.Question{
			"open":  typesafe.NoulQuestion{Instructions: "Does it open?", Criteria: &typesafe.NoulCriteria{True: "It opens.", False: "It stays shut."}},
			"tone":  typesafe.ChoiceQuestion{Instructions: "Which tone?", Criteria: map[string]any{"plain": "Few words.", "grand": nil}},
			"depth": &typesafe.ScoreQuestion{Instructions: "How deep?", Criteria: []any{"Shallow.", "Fair.", "Deep."}},
		},
	}
}

const goodReply = "```json\n" + `{"open": 87, "tone": {"plain": 70, "grand": 30}, "depth": {"0": 10, "1": 20, "2": 70}}` + "\n```"

func newClient(t *testing.T, model *scriptedModel, opts facade.Options) *facade.Client {
	t.Helper()
	client, err := facade.New(model, opts)
	require.NoError(t, err)
	return client
}

func TestSystemOne_answersEveryKindOfQuestion(t *testing.T) {
	t.Parallel()
	model := &scriptedModel{replies: []string{goodReply}}

	got, err := newClient(t, model, facade.Options{}).SystemOne(context.Background(), threeKinds())
	require.NoError(t, err)

	assert.Equal(t, "test/chat", got.Model)
	assert.Equal(t, typesafe.Usage{InputTokens: 10, OutputTokens: 3}, got.Usage)
	assert.Equal(t, typesafe.NoulAnswer{Probability: 0.87}, got.Answers["open"])
	assert.Equal(t, typesafe.ChoiceAnswer{
		Choice: "plain", Confidence: 0.7, Probabilities: map[string]float64{"plain": 0.7, "grand": 0.3},
	}, got.Answers["tone"])
	depth := got.Answers["depth"].(typesafe.ScoreAnswer)
	assert.InDelta(t, 1.6, depth.Score, 1e-9)
	assert.Equal(t, map[int]any{0: "Shallow.", 1: "Fair.", 2: "Deep."}, depth.Legend)

	require.Len(t, model.prompts, 1)
	for _, want := range []string{
		"The shop opens at <nine>.", "Does it open?", "- Yes: It opens.", "- No: It stays shut.",
		"- plain: Few words.", "- grand\n", "- 2: Deep.",
	} {
		assert.Contains(t, model.prompts[0], want)
	}
}

func TestSystemOne_asksAgainWhenTheReplyCannotBeUsed(t *testing.T) {
	t.Parallel()
	cases := map[string]struct{ reply, reason string }{
		"no JSON":            {"Yes, I think so.", "no JSON object"},
		"broken JSON":        {`{"open": }`, "not one valid JSON object"},
		"missing answer":     {`{"open": 87, "tone": {"plain": 70, "grand": 30}}`, `"depth" has no answer`},
		"extra answer":       {`{"open": 87, "tone": {"plain": 70, "grand": 30}, "depth": {"0": 10, "1": 20, "2": 70}, "x": 1}`, "4 answers to 3 questions"},
		"fraction":           {`{"open": 0.87, "tone": {"plain": 70, "grand": 30}, "depth": {"0": 10, "1": 20, "2": 70}}`, "whole number"},
		"null":               {`{"open": null, "tone": {"plain": 70, "grand": 30}, "depth": {"0": 10, "1": 20, "2": 70}}`, "must be a number"},
		"over 100":           {`{"open": 101, "tone": {"plain": 70, "grand": 30}, "depth": {"0": 10, "1": 20, "2": 70}}`, "from 0 to 100"},
		"wrong sum":          {`{"open": 87, "tone": {"plain": 70, "grand": 70}, "depth": {"0": 10, "1": 20, "2": 70}}`, "adds up to 140"},
		"missing option":     {`{"open": 87, "tone": {"plain": 100}, "depth": {"0": 10, "1": 20, "2": 70}}`, `leaves out the option "grand"`},
		"option not offered": {`{"open": 87, "tone": {"plain": 70, "grand": 30, "odd": 0}, "depth": {"0": 10, "1": 20, "2": 70}}`, "not offered"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			model := &scriptedModel{replies: []string{tc.reply, goodReply}}
			got, err := newClient(t, model, facade.Options{}).SystemOne(context.Background(), threeKinds())
			require.NoError(t, err)
			require.Len(t, model.prompts, 2)
			assert.Contains(t, model.prompts[1], tc.reason)
			assert.Equal(t, int64(20), got.Usage.InputTokens, "both attempts are counted")

			model = &scriptedModel{replies: []string{tc.reply}}
			got, err = newClient(t, model, facade.Options{Attempts: 1}).SystemOne(context.Background(), threeKinds())
			require.ErrorIs(t, err, facade.ErrUnusableReply)
			assert.ErrorContains(t, err, tc.reason)
			assert.Nil(t, got)
		})
	}
}

func TestSystemOne_scalesARoundingGap(t *testing.T) {
	t.Parallel()
	request := typesafe.SystemOneRequest{State: "x", Questions: map[string]typesafe.Question{
		"q": typesafe.ScoreQuestion{Criteria: []any{"a", "b", "c"}},
	}}
	model := &scriptedModel{replies: []string{`{"q": {"0": 33, "1": 33, "2": 33}}`}}
	got, err := newClient(t, model, facade.Options{}).SystemOne(context.Background(), request)
	require.NoError(t, err)
	answer := got.Answers["q"].(typesafe.ScoreAnswer)
	assert.InDelta(t, 1, answer.Probabilities[0]+answer.Probabilities[1]+answer.Probabilities[2], 1e-9)
	assert.InDelta(t, 1, answer.Score, 1e-9)
}

func TestSystemOne_doesNotRepeatAFailedCall(t *testing.T) {
	t.Parallel()
	down := errors.New("gateway down")
	model := &scriptedModel{err: down}
	_, err := newClient(t, model, facade.Options{}).SystemOne(context.Background(), threeKinds())
	require.ErrorIs(t, err, down)
	assert.Len(t, model.prompts, 1)
}

func TestSystemOne_refusesABadRequestBeforeCallingTheModel(t *testing.T) {
	t.Parallel()
	ask := func(q typesafe.Question) typesafe.SystemOneRequest {
		return typesafe.SystemOneRequest{State: "x", Questions: map[string]typesafe.Question{"q": q}}
	}
	otherModel := threeKinds()
	otherModel.Model = "test/other"
	var nilQuestion *typesafe.NoulQuestion
	for name, request := range map[string]typesafe.SystemOneRequest{
		"no state":       {Questions: map[string]typesafe.Question{"q": typesafe.NoulQuestion{}}},
		"no questions":   {State: "x"},
		"nil question":   ask(nilQuestion),
		"no choices":     ask(typesafe.ChoiceQuestion{}),
		"no levels":      ask(typesafe.ScoreQuestion{}),
		"other model":    otherModel,
		"bad state":      {State: make(chan int), Questions: map[string]typesafe.Question{"q": typesafe.NoulQuestion{}}},
		"nameless level": ask(typesafe.ScoreQuestion{Criteria: []any{nil}}),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			model := &scriptedModel{}
			_, err := newClient(t, model, facade.Options{}).SystemOne(context.Background(), request)
			require.ErrorIs(t, err, facade.ErrInvalidRequest)
			assert.Empty(t, model.prompts)
		})
	}
}

func TestNew_refusesABadSetup(t *testing.T) {
	t.Parallel()
	_, err := facade.New(nil, facade.Options{})
	require.Error(t, err)
	_, err = facade.New(&scriptedModel{}, facade.Options{Attempts: -1})
	require.Error(t, err)
}

// The score backend must not be able to tell a chat model from a decision model.
func TestFacade_drivesTheScoreBackend(t *testing.T) {
	t.Parallel()
	model := &scriptedModel{replies: []string{`{"depth": {"0": 0, "1": 50, "2": 50}, "is_plain": 90}`}}
	backend, err := jev.NewBackend(newClient(t, model, facade.Options{}), []criteria.CriterionID{"depth"}, jev.Options{})
	require.NoError(t, err)

	got, err := backend.Generate(context.Background(), scoring.ScoreRequest{
		GeneratorOutput: map[string]any{"essay": "text"},
		Feedback:        "one fault",
		Checks:          []scoring.Check{{Name: "is_plain", Question: "Is it plain?"}},
	})
	require.NoError(t, err)
	assert.InDelta(t, 1.5, got.CriterionScores["depth"], 1e-9)
	assert.True(t, got.Checks["is_plain"].Value)
	assert.InDelta(t, 0.9, got.Checks["is_plain"].Probability, 1e-9)
}

// The provider's own client checks every field of the reply, so it proves the
// served answers are System One answers.
func TestHandler_satisfiesTheSystemOneClient(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(facade.Handler(newClient(t, &scriptedModel{replies: []string{goodReply}}, facade.Options{})))
	defer server.Close()
	client, err := typesafe.NewClient(typesafe.WithAPIKey("test"), typesafe.WithBaseURL(server.URL), typesafe.WithDefaultModel("test/chat"))
	require.NoError(t, err)

	got, err := client.SystemOne(context.Background(), threeKinds())
	require.NoError(t, err)
	assert.Equal(t, typesafe.NoulAnswer{Probability: 0.87}, got.Answers["open"])
	assert.Equal(t, "plain", got.Answers["tone"].(typesafe.ChoiceAnswer).Choice)
	assert.InDelta(t, 1.6, got.Answers["depth"].(typesafe.ScoreAnswer).Score, 1e-9)
}

func TestHandler_reportsFailures(t *testing.T) {
	t.Parallel()
	const good = `{"state": "x", "questions": {"q": {"type": "noul"}}}`
	for name, tc := range map[string]struct {
		method, body string
		status       int
	}{
		"wrong method":  {http.MethodGet, "", http.StatusMethodNotAllowed},
		"not JSON":      {http.MethodPost, "{", http.StatusBadRequest},
		"unknown type":  {http.MethodPost, `{"state": "x", "questions": {"q": {"type": "essay"}}}`, http.StatusBadRequest},
		"bad request":   {http.MethodPost, `{"state": "x"}`, http.StatusBadRequest},
		"model is down": {http.MethodPost, good, http.StatusBadGateway},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			recorder := httptest.NewRecorder()
			facade.Handler(newClient(t, &scriptedModel{err: errors.New("down")}, facade.Options{})).
				ServeHTTP(recorder, httptest.NewRequest(tc.method, "/v1/systemone", strings.NewReader(tc.body)))
			assert.Equal(t, tc.status, recorder.Code)
			assert.Contains(t, recorder.Body.String(), `"error"`)
		})
	}
}
