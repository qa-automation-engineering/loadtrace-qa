package lab

import (
	"fmt"
	"testing"
	"time"
)

func gateFixture(t *testing.T) (GateConfig, []GateSample) {
	t.Helper()
	c := GateConfig{Environment: "linux-runner-v1", Target: "fixture", Profile: "ramp", Rate: 35, Seconds: 15, Seed: 1, Operations: map[string]string{"step-1": "GET /orders/{id}", "step-2": "GET /products"}}
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
	var history []GateSample
	for i := range 7 {
		history = append(history, gateSample(fmt.Sprint(i), 100+float64(i), 102, 0, 29))
		history[i].Created = time.Unix(int64(i), 0)
	}
	return c, history
}

func gateSample(id string, order, product, errorPercent, rps float64) GateSample {
	return GateSample{Schema: GateSchema, ID: id, ComparableKey: "matched", State: "completed", Operations: map[string]Summary{
		"GET /orders/{id}": {Count: 250, P95: order, P99: order + 10, ErrorPercent: errorPercent, RPS: rps},
		"GET /products":    {Count: 250, P95: product, P99: product + 10, RPS: rps},
	}}
}

func TestGateDecisions(t *testing.T) {
	c, history := gateFixture(t)
	tests := []struct {
		name    string
		current GateSample
		confirm *GateSample
		want    GateStatus
		repeat  bool
	}{
		{"steady", gateSample("candidate", 103, 101, 0, 29), nil, GatePassed, false},
		{"improved", gateSample("candidate", 80, 101, 0, 29), nil, GatePassed, false},
		{"lag", gateSample("candidate", 160, 104, 0, 29), newSample(gateSample("repeat", 155, 105, 0, 29)), GateRegression, false},
		{"recheck required", gateSample("candidate", 160, 104, 0, 29), nil, GateInsufficient, true},
		{"failed to confirm", gateSample("candidate", 160, 104, 0, 29), newSample(gateSample("repeat", 105, 140, 0, 29)), GateInsufficient, false},
		{"repeat was same ID", gateSample("candidate", 160, 104, 0, 29), newSample(gateSample("candidate", 155, 104, 0, 29)), GateInsufficient, false},
		{"errors", gateSample("candidate", 101, 102, 3, 29), newSample(gateSample("repeat", 103, 104, 2, 29)), GateRegression, false},
		{"different throughput", gateSample("candidate", 105, 102, 0, 14), nil, GateInsufficient, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := c.Evaluate(tt.current, history, tt.confirm)
			if got.Status != tt.want || got.NeedsRepeat != tt.repeat {
				t.Fatalf("got %s, repeat=%t: %s", got.Status, got.NeedsRepeat, got.Reason)
			}
		})
	}
}

func newSample(s GateSample) *GateSample { return &s }

func TestGateRejectsWeakEvidence(t *testing.T) {
	c, history := gateFixture(t)
	candidate := gateSample("candidate", 180, 102, 0, 29)
	candidate.ComparableKey = "different-profile"
	if got := c.Evaluate(candidate, history, nil); got.Status != GateInsufficient {
		t.Fatal(got.Status)
	}
	candidate.ComparableKey = "matched"
	candidate.Dropped = 1
	if got := c.Evaluate(candidate, history, nil); got.Status != GateInsufficient {
		t.Fatal(got.Status)
	}
	candidate.Dropped = 0
	delete(candidate.Operations, "GET /products")
	if got := c.Evaluate(candidate, history, nil); got.Status != GateInsufficient {
		t.Fatal(got.Status)
	}
	candidate = gateSample("candidate", 160, 102, 0, 29)
	if got := c.Evaluate(candidate, append(history[:3], history[:3]...), nil); len(got.Baseline) != 3 || got.Status != GateInsufficient {
		t.Fatalf("duplicate evidence: %+v", got)
	}
	candidate.State = "failed"
	if got := c.Evaluate(candidate, history, nil); got.Status != GateError {
		t.Fatal(got.Status)
	}
}
