package factory

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	stropdspy "github.com/behaviorengineering/strop/pkg/dspy"
	"github.com/behaviorengineering/strop/pkg/evaluation"
	"github.com/behaviorengineering/strop/pkg/evaluation/criteria"
	"github.com/behaviorengineering/strop/pkg/evaluation/faults"
	"github.com/behaviorengineering/strop/pkg/evaluation/scoring"

	"github.com/XiaoConstantine/dspy-go/pkg/core"
	"github.com/XiaoConstantine/dspy-go/pkg/interceptors"
)

type fixedScores struct{ feedback string }

func (s *fixedScores) Generate(_ context.Context, req scoring.ScoreRequest, _ ...core.Option) (scoring.ScoreResult, error) {
	s.feedback = req.Feedback
	return scoring.ScoreResult{CriterionScores: map[string]float64{"rule_a": 1}, DirectivesAck: "scored"}, nil
}

// The whole path against a stand-in server: a malformed list of faults is asked
// for again, and a role of the same name without stages is left alone.
func TestStagedEvaluator_retriesMalformedFaults(t *testing.T) {
	answers := []string{
		`<response><directives_ack><![CDATA[ack]]></directives_ack><zib><![CDATA[notes]]></zib><faults><item><![CDATA[it is all wrong]]></item></faults></response>`,
		`<response><directives_ack><![CDATA[ack]]></directives_ack><zib><![CDATA[notes < 2]]></zib><faults><item><![CDATA[1. rule_a | "the words" | A plan cannot want.]]></item></faults></response>`,
		`<response><directives_ack><![CDATA[ack]]></directives_ack><feedback><![CDATA[[✓] All criteria met.]]></feedback></response>`,
	}
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		content, _ := json.Marshal(answers[min(calls, len(answers)-1)])
		calls++
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, strings.Replace(chatAnswer, `"hello"`, string(content), 1))
	}))
	t.Cleanup(srv.Close)

	setup := NewInterceptorSetup(InterceptorSetupConfig{RetryConfig: &interceptors.RetryConfig{MaxAttempts: 3, Delay: time.Millisecond}})
	f := NewEvaluatorFactory(NewModuleConfigurator(NewLLMFactory(nil, 10*time.Second), setup, nil))
	provider := stropdspy.ProviderConfig{APISchema: apiSchemaOpenAI, APIKey: "k", BaseURL: srv.URL + "/v1", Model: "m"}
	scores := &fixedScores{}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	run := func(stages []stropdspy.EvaluatorStage) map[string]any {
		t.Helper()
		mods, err := CreateChainedEvaluatorsFromConfig(f, ctx, provider, nil, nil, &stropdspy.ChainedEvaluatorConfig{
			Signature: stropdspy.DefaultChainedEvaluatorSignature(),
			RolePrompts: map[evaluation.EvaluatorKey]stropdspy.ChainedEvaluatorRolePrompts{"editor": {
				FeedbackAnalysisPrompt: "The rules.",
				ScoreGenerationPrompt:  "CRITERION ID MAPPING\n- Rule A → \"rule_a\"\n",
				Stages:                 stages,
			}},
			ScoreBackendFactory: func(evaluation.EvaluatorKey, []criteria.CriterionID, string) (scoring.Backend, error) {
				return scores, nil
			},
		}, stropdspy.DefaultEvaluatorSignatureFormatter(), "test")
		require.NoError(t, err)
		outs, err := mods["editor"].Process(ctx, map[string]any{
			stropdspy.FieldGeneratorInput:  map[string]any{"version": 1},
			stropdspy.FieldGeneratorOutput: map[string]any{"text": "the words"},
		})
		require.NoError(t, err)
		return outs
	}

	outs := run([]stropdspy.EvaluatorStage{{Name: "zib", Holds: "What it found.", Task: "Find."}})
	assert.Equal(t, 2, calls)
	assert.Equal(t, `- [ ] [editor] rule_a: "the words": A plan cannot want.`, scores.feedback)
	assert.Equal(t, "notes < 2", outs[stropdspy.FieldFindings].(*faults.Findings).StageNotes[0].Text)

	outs = run(nil)
	assert.Equal(t, 3, calls)
	assert.Equal(t, "[✓] All criteria met.", outs[stropdspy.FieldFeedback])
	assert.NotContains(t, outs, stropdspy.FieldFindings)
}
