package dspy

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The feedback step used to be told to write a score breakdown, so scores
// leaked into the checklist although a separate step sets them.
func TestChainedEvaluator_onlyTheScoreStepIsAskedForScores(t *testing.T) {
	t.Parallel()
	mod, err := CreateChainedEvaluatorModule(
		DefaultChainedEvaluatorSignature(), "Test Evaluator", "Analyze feedback.",
		"CRITERION ID MAPPING\n- Instruction Compliance → \"instruction_compliance\"\n",
		DefaultEvaluatorPersona, DefaultEvaluatorSignatureFormatter(),
	)
	require.NoError(t, err)
	feedback := mod.GetFeedbackAnalysisModule().GetSignature().Instruction
	score := mod.GetScoreGenerationModule().GetSignature().Instruction

	for _, asked := range []string{"SCORE BREAKDOWN", "{points}", ScoreAlignmentInstruction, "or scores in"} {
		assert.NotContains(t, feedback, asked)
	}
	assert.Equal(t, 1, strings.Count(feedback, "NEVER write a score, points or a rating in <feedback>"))
	assert.Contains(t, score, ScoreAlignmentInstruction)
	assert.NotContains(t, score, "NEVER write a score")
}
