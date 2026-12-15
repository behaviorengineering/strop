package dspy

import (
	"context"
	"testing"

	"github.com/XiaoConstantine/dspy-go/pkg/core"
	"github.com/stretchr/testify/require"

	dspymodules "github.com/behaviorengineering/strop/pkg/dspy/modules"
	"github.com/behaviorengineering/strop/pkg/evaluation/scoring"
)

func TestLLMScoreBackend_refusesChecks(t *testing.T) {
	t.Parallel()
	sig := core.NewSignature(
		[]core.InputField{{Field: core.NewField(FieldFeedback)}},
		[]core.OutputField{{Field: core.NewField(FieldCriterionScores)}},
	)
	backend := NewLLMScoreBackend(dspymodules.NewEvaluator(sig, "score"))
	_, err := backend.Generate(context.Background(), scoring.ScoreRequest{
		Feedback: "checklist",
		Checks:   []scoring.Check{{Name: "s00", Question: "Does sentence 0 fail?"}},
	})
	require.ErrorContains(t, err, "does not answer checks")
}
