package factory

import (
	"context"
	"fmt"

	stroplog "github.com/behaviorengineering/strop/pkg/log"

	stropdspy "github.com/behaviorengineering/strop/pkg/dspy"
	dspymodules "github.com/behaviorengineering/strop/pkg/dspy/modules"
	stropvalidation "github.com/behaviorengineering/strop/pkg/dspy/validation"

	"github.com/XiaoConstantine/dspy-go/pkg/core"
)

// ModuleConfigurator encapsulates generic module setup patterns (LLM, interceptors, XML output).
// This is the foundation that all other factories use for module configuration.
type ModuleConfigurator struct {
	llmFactory       *LLMFactory
	interceptorSetup *InterceptorSetup
	logger           stroplog.Logger
}

// NewModuleConfigurator creates a new module configurator.
func NewModuleConfigurator(
	llmFactory *LLMFactory,
	interceptorSetup *InterceptorSetup,
	logger stroplog.Logger,
) *ModuleConfigurator {
	if llmFactory == nil {
		panic("llmFactory cannot be nil")
	}
	if interceptorSetup == nil {
		panic("interceptorSetup cannot be nil")
	}
	return &ModuleConfigurator{
		llmFactory:       llmFactory,
		interceptorSetup: interceptorSetup,
		logger:           logger,
	}
}

// SetupModule configures a module with LLM, XML output, and interceptors.
// Accepts DirectivesCoT or bare Predict.
func (c *ModuleConfigurator) SetupModule(
	ctx context.Context,
	provider stropdspy.ProviderConfig,
	module core.Module,
	errorPrefix string,
) error {
	if err := provider.Validate(); err != nil {
		return fmt.Errorf(ErrInvalidProviderConfig, err)
	}

	predict, err := dspymodules.PredictOf(module)
	if err != nil {
		return fmt.Errorf("%s: %w", errorPrefix, err)
	}
	interceptable, err := dspymodules.AsInterceptable(module)
	if err != nil {
		return fmt.Errorf("%s: %w", errorPrefix, err)
	}

	// Create LLM instance.
	llmInstance, err := c.llmFactory.CreateLLM(ctx, provider)
	if err != nil {
		return fmt.Errorf(ErrLLMSetupFailed, errorPrefix, err)
	}

	switch m := module.(type) {
	case *dspymodules.DirectivesCoT:
		m.SetLLM(llmInstance)
	default:
		predict.LLM = llmInstance
	}

	if c.logger != nil {
		c.logger.WithFields(map[string]interface{}{
			logFieldModule: errorPrefix,
			"llm_type":     fmt.Sprintf("%T", llmInstance),
		}).Debug("🔧 Module setup: LLM type set on Predict.LLM")
	}

	existingInterceptors := interceptable.GetInterceptors()
	xmlAlreadyEnabled := predict.IsXMLModeEnabled()

	var xmlInterceptor core.ModuleInterceptor
	if xmlAlreadyEnabled && len(existingInterceptors) > 0 {
		xmlInterceptor = existingInterceptors[len(existingInterceptors)-1]
		existingInterceptors = existingInterceptors[:len(existingInterceptors)-1]
		interceptable.SetInterceptors(existingInterceptors)
	}

	c.interceptorSetup.AddInterceptors(interceptable, provider)

	if xmlAlreadyEnabled && xmlInterceptor != nil {
		c.interceptorSetup.EnableStructuredOutput(interceptable, predict)
	} else if !xmlAlreadyEnabled {
		c.interceptorSetup.EnableStructuredOutput(interceptable, predict)
	}

	if c.interceptorSetup.logger != nil {
		interceptors := interceptable.GetInterceptors()
		c.interceptorSetup.logger.WithFields(map[string]interface{}{
			logFieldModule:           errorPrefix,
			logFieldInterceptorCount: len(interceptors),
			"xml_enabled":            predict.IsXMLModeEnabled(),
		}).Debug("Module setup complete - interceptors configured")
	}

	return nil
}

// addStageValidator makes a malformed staged answer fail inside the finding call,
// where the retry can ask again. It goes on this one module, not in the validator
// registry, because two jobs may share a role name and only one of them have stages.
func (c *ModuleConfigurator) addStageValidator(chainedModule, feedbackAnalysisModule core.Module) error {
	staged, ok := chainedModule.(interface {
		HasStages() bool
		ValidateStages(answer map[string]any) error
	})
	if !ok || !staged.HasStages() {
		return nil
	}
	interceptable, err := dspymodules.AsInterceptable(feedbackAnalysisModule)
	if err != nil {
		return err
	}
	chain := interceptable.GetInterceptors()
	if len(chain) == 0 {
		return fmt.Errorf("staged evaluator has no structured output parser")
	}
	validate := func(_ context.Context, _, outputs map[string]any, _ *core.ModuleInfo) error {
		return staged.ValidateStages(outputs)
	}
	var validationLogger stropvalidation.Logger
	if c.interceptorSetup.logger != nil {
		validationLogger = c.interceptorSetup.logger
	}
	// SetupModule puts the parser last, so the check just before it reads parsed fields.
	parser := len(chain) - 1
	withCheck := append([]core.ModuleInterceptor(nil), chain[:parser]...)
	withCheck = append(withCheck, stropvalidation.ValidationInterceptor(validate, validationLogger), chain[parser])
	interceptable.SetInterceptors(withCheck)
	return nil
}

// SetupChainedModule configures a chained module by setting up both internal modules.
// Chained modules contain two internal modules (e.g., feedback analysis + score generation).
// scoreLLMProvider must be non-nil when the score generation LLM module is present; pass nil when score uses an injected backend only.
func (c *ModuleConfigurator) SetupChainedModule(
	ctx context.Context,
	feedbackProvider stropdspy.ProviderConfig,
	scoreLLMProvider *stropdspy.ProviderConfig,
	chainedModule core.Module,
	errorPrefix string,
) error {
	// Try to cast to interface that exposes internal modules.
	if cm, ok := chainedModule.(interface {
		GetFeedbackAnalysisModule() core.Module
		GetScoreGenerationModule() core.Module
	}); ok {
		feedbackAnalysisModule := cm.GetFeedbackAnalysisModule()
		if err := c.SetupModule(ctx, feedbackProvider, feedbackAnalysisModule, errorPrefix+" - Feedback Analysis"); err != nil {
			return err
		}
		if err := c.addStageValidator(chainedModule, feedbackAnalysisModule); err != nil {
			return fmt.Errorf("%s - Feedback Analysis: %w", errorPrefix, err)
		}

		scoreModule := cm.GetScoreGenerationModule()
		if scoreModule != nil {
			if scoreLLMProvider == nil {
				return fmt.Errorf("%s - Score Generation: LLM provider is required when score module is present", errorPrefix)
			}
			if err := c.SetupModule(ctx, *scoreLLMProvider, scoreModule, errorPrefix+" - Score Generation"); err != nil {
				return err
			}
			return nil
		}
		if scoreLLMProvider != nil {
			return fmt.Errorf("%s - Score Generation: score LLM provider set but score module is nil (JEV backend)", errorPrefix)
		}
		return nil
	}
	return fmt.Errorf("chained module does not implement required interface for setup")
}
