package dspy

import (
	"fmt"

	"github.com/behaviorengineering/strop/pkg/evaluation"
	"github.com/behaviorengineering/strop/pkg/evaluation/criteria"
	"github.com/behaviorengineering/strop/pkg/evaluation/faults"
	"github.com/behaviorengineering/strop/pkg/evaluation/scoring"

	"github.com/XiaoConstantine/dspy-go/pkg/core"
)

// ChainedEvaluatorRolePrompts holds the two prompts for a chained evaluator (feedback analysis then score generation).
type ChainedEvaluatorRolePrompts struct {
	FeedbackAnalysisPrompt string
	ScoreGenerationPrompt  string
	// Stages, when set, are the steps the evaluator works through before it lists
	// its faults, in order. FeedbackAnalysisPrompt then holds only the persona's
	// job and the rules. Empty keeps the single feedback field.
	Stages []EvaluatorStage
	// FaultsTask optionally replaces the wording that turns the last stage into the list of faults.
	FaultsTask string
}

// ChainedEvaluatorConfig is the shared configuration for chained evaluators (feedback -> score).
// Pipelines fill this and use CreateChainedModulesFromConfig to build modules.
type ChainedEvaluatorConfig struct {
	Signature    core.Signature
	RolePrompts  map[evaluation.EvaluatorKey]ChainedEvaluatorRolePrompts
	Persona      string                 // Optional: how the evaluator should behave; rendered first in both feedback and score when non-empty
	CriterionIDs []criteria.CriterionID // Optional; used by workflows for role-to-criteria mapping. Can be nil.
	// ScoreBackendFactory optionally replaces the LLM score step for matching roles (e.g. JEV). Nil keeps LLM scoring.
	ScoreBackendFactory func(role evaluation.EvaluatorKey, criterionIDs []criteria.CriterionID, scorePrompt string) (scoring.Backend, error)
	// FaultJudgeFactory optionally returns the decision calls that keep or drop each fault, in
	// order. They run before scoring. Return none for a role without stages.
	FaultJudgeFactory func(role evaluation.EvaluatorKey, criterionIDs []criteria.CriterionID) ([]faults.Judge, error)
	// ParentModifiers are host-owned parent/leaf packs. Ranked after parent scoring when the parent is below max.
	ParentModifiers []criteria.ParentModifiers
	// LeafScoreBackendFactory builds a score backend for dinged-parent leaves. Nil skips leaf ranking.
	LeafScoreBackendFactory func() (scoring.Backend, error)
}

// CreateChainedModulesFromConfig builds a chained evaluator module for each role in config.RolePrompts.
// Modules are not yet configured (no LLM/interceptors); use the factory's CreateChainedEvaluatorsFromConfig to create and setup.
func CreateChainedModulesFromConfig(
	config *ChainedEvaluatorConfig,
	formatter EvaluatorSignatureFormatter,
) (map[evaluation.EvaluatorKey]core.Module, error) {
	if config == nil {
		return nil, fmt.Errorf("ChainedEvaluatorConfig is required")
	}
	if len(config.RolePrompts) == 0 {
		return nil, fmt.Errorf("ChainedEvaluatorConfig.RolePrompts cannot be empty")
	}
	out := make(map[evaluation.EvaluatorKey]core.Module, len(config.RolePrompts))
	for role, prompts := range config.RolePrompts {
		criterionIDs := criteria.ParseCriterionIDsFromMappingPrompt(prompts.ScoreGenerationPrompt)
		var scoreBackend scoring.Backend
		if config.ScoreBackendFactory != nil {
			backend, factoryErr := config.ScoreBackendFactory(role, criterionIDs, prompts.ScoreGenerationPrompt)
			if factoryErr != nil {
				return nil, fmt.Errorf("create score backend for role %q: %w", role, factoryErr)
			}
			scoreBackend = backend
		}
		var faultJudges []faults.Judge
		if config.FaultJudgeFactory != nil {
			judges, judgeErr := config.FaultJudgeFactory(role, criterionIDs)
			if judgeErr != nil {
				return nil, fmt.Errorf("create fault judges for role %q: %w", role, judgeErr)
			}
			faultJudges = judges
		}
		mod, err := createChainedEvaluatorModule(chainedEvaluatorSpec{
			signature:       config.Signature,
			roleName:        role.String(),
			prompts:         prompts,
			persona:         config.Persona,
			formatSignature: formatter,
			scoreBackend:    scoreBackend,
			faultJudges:     faultJudges,
		})
		if err != nil {
			return nil, fmt.Errorf("create chained evaluator for role %q: %w", role, err)
		}
		if len(config.ParentModifiers) > 0 && config.LeafScoreBackendFactory != nil {
			leafBackend, leafErr := config.LeafScoreBackendFactory()
			if leafErr != nil {
				return nil, fmt.Errorf("create leaf score backend for role %q: %w", role, leafErr)
			}
			mod.SetParentLeafRank(config.ParentModifiers, leafBackend)
		}
		out[role] = mod
	}
	return out, nil
}
