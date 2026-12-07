package lab

import "testing"

func budgetValue(n float64) *float64 { return &n }

func TestBudgetDecisionMatrix(t *testing.T) {
	config, history := gateFixture(t)
	config.Schema, config.History, config.Budget = 2, GateAdvisory, GateRequired
	config.Budgets = map[string]GateBudget{"GET /orders/{id}": {P95MS: budgetValue(150), ErrorPercent: budgetValue(0)}}
	if err := config.Validate(); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name       string
		candidate  GateSample
		repeat     *GateSample
		history    []GateSample
		want       GateStatus
		historyOut GateStatus
		budgetOut  GateStatus
		confirmed  int
		needs      bool
	}{
		{"steady", gateSample("c", 100, 100, 0, 29), nil, history, GatePassed, GatePassed, GatePassed, 0, false},
		{"absent history", gateSample("c", 150, 100, 0, 29), nil, nil, GateInsufficient, GateInsufficient, GatePassed, 0, false},
		{"budget only", gateSample("c", 151, 100, 0, 29), newSample(gateSample("r", 151, 100, 0, 29)), nil, GateRegression, GateInsufficient, GateRegression, 1, false},
		{"history only", gateSample("c", 140, 100, 0, 29), newSample(gateSample("r", 140, 100, 0, 29)), history, GateRegression, GateRegression, GatePassed, 1, false},
		{"both controls", gateSample("c", 160, 100, 0, 29), newSample(gateSample("r", 151, 100, 0, 29)), history, GateRegression, GateRegression, GateRegression, 2, false},
		{"other metric repeated", gateSample("c", 151, 100, 0, 29), newSample(gateSample("r", 130, 100, 2, 29)), nil, GateInsufficient, GateInsufficient, GateInsufficient, 0, false},
		{"rate drift", gateSample("c", 151, 100, 0, 29), newSample(gateSample("r", 151, 100, 0, 10)), nil, GateInsufficient, GateInsufficient, GateInsufficient, 0, false},
		{"unrounded breach", gateSample("c", 150.00001, 100, 0, 29), nil, nil, GateInsufficient, GateInsufficient, GateInsufficient, 0, true},
		{"errors exceed zero", gateSample("c", 110, 100, 0.4, 29), newSample(gateSample("r", 109, 100, 0.4, 29)), nil, GateRegression, GateInsufficient, GateRegression, 1, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r := config.Evaluate(tc.candidate, tc.history, tc.repeat)
			confirmed := 0
			for _, finding := range r.Findings {
				if finding.Confirmed {
					confirmed++
				}
			}
			if r.Status != tc.want || r.Controls["history"].Status != tc.historyOut || r.Controls["budget"].Status != tc.budgetOut || confirmed != tc.confirmed || r.NeedsRepeat != tc.needs {
				t.Fatalf("unexpected result %+v", r)
			}
			if tc.name == "absent history" && r.RequiredInsufficient {
				t.Fatal("advisory history should not turn insufficient data into a required failure")
			}
		})
	}
}

func TestBudgetP99CoverageAndOtherOperation(t *testing.T) {
	config, _ := gateFixture(t)
	config.Schema, config.History, config.Budget = 2, GateOff, GateRequired
	config.Budgets = map[string]GateBudget{
		"GET /orders/{id}": {P99MS: budgetValue(200)},
		"GET /products":    {P95MS: budgetValue(100)},
	}
	if err := config.Validate(); err != nil {
		t.Fatal(err)
	}
	candidate := gateSample("c", 210, 101, 0, 29)
	repeat := gateSample("r", 209, 105, 0, 29)
	r := config.Evaluate(candidate, nil, &repeat)
	if r.Status != GateRegression || len(r.Controls["budget"].Gaps) != 2 || len(r.Findings) != 1 ||
		r.Findings[0].Operation != "GET /products" {
		t.Fatalf("p99 gap must not hide a confirmed breach on another operation: %+v", r)
	}
	for _, item := range []*GateSample{&candidate, &repeat} {
		s := item.Operations["GET /orders/{id}"]
		s.Count = 1000
		item.Operations["GET /orders/{id}"] = s
	}
	if got := config.Evaluate(candidate, nil, &repeat); len(got.Findings) != 2 {
		t.Fatalf("p99 should be evaluated at 1000 samples: %+v", got)
	}
	repeat.Dropped = 1
	if got := config.Evaluate(candidate, nil, &repeat); got.Status != GateInsufficient {
		t.Fatalf("a run with dropped iterations cannot confirm a breach: %+v", got)
	}
}
