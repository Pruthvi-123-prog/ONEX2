package controller

import "testing"

func TestRecommendedSubtaskBatchSize(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		input string
		want  int
	}{
		{
			name:  "url only pentest target runs sequentially",
			input: "https://atriadigitalcampus.com/EDUApp/",
			want:  sequentialSubtaskBatch,
		},
		{
			name:  "explicit pentest request runs sequentially",
			input: "Perform a penetration test against https://example.test and map the attack surface",
			want:  sequentialSubtaskBatch,
		},
		{
			name:  "generic coding task keeps default parallelism",
			input: "Refactor the React table and add tests",
			want:  defaultSubtaskBatchSize,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			tw := &taskWorker{
				taskCtx: &TaskContext{
					TaskInput: tt.input,
				},
			}

			if got := tw.recommendedSubtaskBatchSize(); got != tt.want {
				t.Fatalf("recommendedSubtaskBatchSize() = %d, want %d", got, tt.want)
			}
		})
	}
}
