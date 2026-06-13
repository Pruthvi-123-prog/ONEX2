package providers

import "testing"

func TestFlowUsageCapReached(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		totalCost float64
		cap       float64
		want      bool
	}{
		{name: "disabled when cap is zero", totalCost: 10, cap: 0, want: false},
		{name: "below cap", totalCost: 1.99, cap: 2.0, want: false},
		{name: "equal to cap", totalCost: 2.0, cap: 2.0, want: true},
		{name: "above cap", totalCost: 2.01, cap: 2.0, want: true},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got := flowUsageCapReached(tt.totalCost, tt.cap)
			if got != tt.want {
				t.Fatalf("flowUsageCapReached(%v, %v) = %v, want %v", tt.totalCost, tt.cap, got, tt.want)
			}
		})
	}
}
