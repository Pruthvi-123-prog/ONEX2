package nvidia

import "testing"

func TestExecutorCandidatesExcludeUtilityModelWhenReasoningExists(t *testing.T) {
	routeCfg := routeConfig{
		reasoningModel: DefaultPlannerModel,
		plannerModel:   DefaultPlannerModel,
		executorModel:  DefaultPlannerModel,
		fastModel:      DefaultNvidiaFastModel,
		utilityModel:   DefaultNvidiaFastModel,
	}

	available := []string{
		DefaultNvidiaFastModel,
		DefaultPlannerModel,
		DefaultFallbackModel,
	}

	candidates := candidateModelsForClass(ModelClassExecutor, routeCfg, available)
	for _, model := range candidates {
		if model == DefaultNvidiaFastModel {
			t.Fatalf("executor candidates = %v, unexpected utility model %q", candidates, DefaultNvidiaFastModel)
		}
	}
}
