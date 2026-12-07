package lab

import (
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"
	"sort"
	"time"
)

const GateSchema = 1

type GateStatus string

const (
	GatePassed       GateStatus = "passed"
	GateRegression   GateStatus = "regression"
	GateInsufficient GateStatus = "insufficient_data"
	GateError        GateStatus = "execution_error"
)

// GateConfig is trusted repository configuration. Operations map stable k6
// step labels to operator-supplied route templates, never captured URLs.
type GateConfig struct {
	Schema                int                   `json:"schema,omitempty"`
	History               GateControl           `json:"history,omitempty"`
	Budget                GateControl           `json:"budget,omitempty"`
	Budgets               map[string]GateBudget `json:"budgets,omitempty"`
	Environment           string                `json:"environment"`
	Target                string                `json:"target"`
	Profile               string                `json:"profile"`
	Rate                  int                   `json:"rate"`
	Seconds               int                   `json:"seconds"`
	Seed                  int                   `json:"seed"`
	Operations            map[string]string     `json:"operations"`
	MinSamples            int                   `json:"min_samples"`
	MinBaseline           int                   `json:"min_baseline"`
	MaxBaseline           int                   `json:"max_baseline"`
	MinDeltaMS            float64               `json:"min_delta_ms"`
	MinDeltaPercent       float64               `json:"min_delta_percent"`
	MinErrorPoints        float64               `json:"min_error_points"`
	RateTolerancePercent  float64               `json:"rate_tolerance_percent"`
	IncludePublicWorkload bool                  `json:"include_public_workload,omitempty"`
}

var gateName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,63}$`)
var gateStep = regexp.MustCompile(`^step-([1-9]|1[0-9]|2[0-4])$`)
var gateRoute = regexp.MustCompile(`^(GET|HEAD|POST|PUT|PATCH|DELETE|OPTIONS) /[A-Za-z0-9_./{}-]{0,120}$`)

func (c *GateConfig) Validate() error {
	if c.MinSamples == 0 {
		c.MinSamples = 200
	}
	if c.MinBaseline == 0 {
		c.MinBaseline = 5
	}
	if c.MaxBaseline == 0 {
		c.MaxBaseline = 10
	}
	if c.MinDeltaMS == 0 {
		c.MinDeltaMS = 20
	}
	if c.MinDeltaPercent == 0 {
		c.MinDeltaPercent = 20
	}
	if c.MinErrorPoints == 0 {
		c.MinErrorPoints = 1
	}
	if c.RateTolerancePercent == 0 {
		c.RateTolerancePercent = 15
	}
	if !gateName.MatchString(c.Environment) || !gateName.MatchString(c.Target) ||
		!slices.Contains([]string{"ramp", "spike", "stress"}, c.Profile) || c.Rate < 1 || c.Rate > 100 || c.Seconds < 6 || c.Seconds > 120 ||
		c.MinSamples < 200 || c.MinSamples > 60000 || c.MinBaseline < 5 || c.MaxBaseline < c.MinBaseline || c.MaxBaseline > 30 ||
		c.MinDeltaMS <= 0 || c.MinDeltaPercent <= 0 || c.MinErrorPoints <= 0 || c.MinErrorPoints > 100 ||
		c.RateTolerancePercent <= 0 || c.RateTolerancePercent > 30 || len(c.Operations) == 0 || len(c.Operations) > 24 {
		return errors.New("invalid gate configuration, workload bounds or statistical policy")
	}
	for _, value := range []float64{c.MinDeltaMS, c.MinDeltaPercent, c.MinErrorPoints, c.RateTolerancePercent} {
		if math.IsNaN(value) || math.IsInf(value, 0) {
			return errors.New("non-finite gate configuration")
		}
	}
	labels := map[string]bool{}
	for key, label := range c.Operations {
		if !gateStep.MatchString(key) || !gateRoute.MatchString(label) || labels[label] {
			return errors.New("operation labels must be unique METHOD /route templates keyed by step-N")
		}
		labels[label] = true
	}
	return c.validateControls(labels)
}

type GateSample struct {
	Schema        int                `json:"schema"`
	ID            string             `json:"id"`
	Revision      string             `json:"revision"`
	Engine        string             `json:"engine,omitempty"`
	Created       time.Time          `json:"created"`
	ComparableKey string             `json:"comparable_key"`
	State         string             `json:"state"`
	Dropped       int                `json:"dropped"`
	Operations    map[string]Summary `json:"operations"`
}

// Observe copies measurements only. Addresses, headers, bodies, diagnostics,
// request variables and credentials are intentionally absent.
func (c GateConfig) Observe(run Run) GateSample {
	key := fingerprint(struct {
		Environment, Target, Scenario, Engine, Profile string
		Rate, Seconds, Seed                            int
		Operations                                     map[string]string
	}{c.Environment, run.Config.Target, run.Config.Scenario, run.Engine, run.Config.Profile,
		run.Config.Rate, run.Config.Seconds, run.Config.Seed, c.Operations})
	s := GateSample{Schema: GateSchema, ID: run.ID, Revision: run.Config.Revision, Engine: run.Engine, Created: run.Created, ComparableKey: key,
		State: run.State, Dropped: run.Overall.Dropped, Operations: map[string]Summary{}}
	if run.Config.Target != c.Target || run.Config.Rate != c.Rate || run.Config.Seconds != c.Seconds ||
		run.Config.Profile != c.Profile || run.Config.Seed != c.Seed || run.Config.Scenario == "" || run.Engine == "" {
		s.State = "invalid_configuration"
	}
	for step, label := range c.Operations {
		if m, ok := run.Operations[step]; ok {
			s.Operations[label] = m
		}
	}
	return s
}

type GateFinding struct {
	Rule         string   `json:"rule,omitempty"`
	Limit        *float64 `json:"limit,omitempty"`
	Confirmed    bool     `json:"confirmed,omitempty"`
	Operation    string   `json:"operation"`
	Metric       string   `json:"metric"`
	Baseline     float64  `json:"baseline"`
	BaselinePeak float64  `json:"baseline_peak"`
	Candidate    float64  `json:"candidate"`
	Repeat       *float64 `json:"repeat,omitempty"`
	Samples      int      `json:"samples"`
}

type GateResult struct {
	Schema               int                   `json:"schema,omitempty"`
	Controls             map[string]GateCheck  `json:"controls,omitempty"`
	Budgets              map[string]GateBudget `json:"budgets,omitempty"`
	RejectedHistory      map[string]int        `json:"rejected_history,omitempty"`
	RequiredInsufficient bool                  `json:"required_insufficient,omitempty"`
	Status               GateStatus            `json:"status"`
	Reason               string                `json:"reason"`
	NeedsRepeat          bool                  `json:"needs_repeat"`
	Baseline             []GateSample          `json:"baseline"`
	Candidate            GateSample            `json:"candidate"`
	Confirmation         *GateSample           `json:"confirmation,omitempty"`
	Findings             []GateFinding         `json:"findings"`
}

func (c GateConfig) usable(s GateSample) bool {
	if s.Schema != GateSchema || s.State != "completed" || s.ID == "" || s.Dropped != 0 {
		return false
	}
	for _, op := range c.Operations {
		m, ok := s.Operations[op]
		if !ok || m.Count < c.MinSamples || m.RPS <= 0 || m.P95 < 0 || m.P99 < m.P95 || m.ErrorPercent < 0 || m.ErrorPercent > 100 {
			return false
		}
	}
	return true
}

func (c GateConfig) BaselineEligible(s GateSample) bool { return c.usable(s) }

func (c GateConfig) comparable(a, b GateSample) bool {
	return c.rejection(a, b) == ""
}

func (c GateConfig) rejection(a, b GateSample) string {
	switch {
	case a.ID == b.ID:
		return "duplicate_run"
	case b.Engine != "" && a.Engine != "" && a.Engine != b.Engine:
		return "different_engine"
	case a.ComparableKey != b.ComparableKey:
		return "different_workload_or_environment"
	case b.Dropped != 0:
		return "dropped_iterations"
	case !c.usable(b):
		return "invalid_or_insufficient_sample"
	}
	for _, op := range c.Operations {
		if math.Abs(a.Operations[op].RPS-b.Operations[op].RPS) > b.Operations[op].RPS*c.RateTolerancePercent/100 {
			return "different_achieved_rate"
		}
	}
	return ""
}

func (c GateConfig) evaluateHistory(candidate GateSample, history []GateSample, repeat *GateSample) GateResult {
	r := GateResult{Status: GateInsufficient, Candidate: candidate, Confirmation: repeat}
	if candidate.State != "completed" {
		r.Status, r.Reason = GateError, "candidate run did not complete"
		return r
	}
	if !c.usable(candidate) {
		r.Reason = "candidate has missing operations, too few samples or dropped iterations"
		return r
	}
	sorted := slices.Clone(history)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].Created.After(sorted[j].Created) })
	seen := map[string]bool{}
	for _, base := range sorted {
		reason := c.rejection(candidate, base)
		switch {
		case seen[base.ID], repeat != nil && base.ID == repeat.ID:
			reason = "duplicate_run"
		}
		if reason != "" {
			if c.Schema == 2 {
				if r.RejectedHistory == nil {
					r.RejectedHistory = map[string]int{}
				}
				r.RejectedHistory[reason]++
			}
			continue
		}
		seen[base.ID] = true
		r.Baseline = append(r.Baseline, base)
		if len(r.Baseline) >= c.MaxBaseline {
			break
		}
	}
	if len(r.Baseline) < c.MinBaseline {
		r.Reason = fmt.Sprintf("only %d/%d comparable baseline runs (including achieved throughput)", len(r.Baseline), c.MinBaseline)
		return r
	}
	r.Findings = c.find(candidate, r.Baseline)
	if len(r.Findings) == 0 {
		r.Status, r.Reason = GatePassed, "no threshold breach outside the baseline range"
		return r
	}
	if repeat == nil {
		r.Reason, r.NeedsRepeat = "candidate exceeded the threshold; confirmation required", true
		return r
	}
	if repeat.State != "completed" {
		r.Status, r.Reason = GateError, "confirmation run did not complete"
		return r
	}
	// The repeat must match the candidate and every member of the same
	// baseline. Do not silently substitute a different reference population.
	if !c.comparable(candidate, *repeat) {
		r.Reason = "confirmation is not comparable to the candidate"
		return r
	}
	for _, base := range r.Baseline {
		if !c.comparable(*repeat, base) {
			r.Reason = "confirmation is not comparable to the same baseline"
			return r
		}
	}
	var confirmed []GateFinding
	repeatedFindings := c.find(*repeat, r.Baseline)
	for _, f := range r.Findings {
		for _, again := range repeatedFindings {
			if f.Operation == again.Operation && f.Metric == again.Metric {
				f.Repeat = &again.Candidate
				confirmed = append(confirmed, f)
			}
		}
	}
	if len(confirmed) == 0 {
		r.Reason = "the same operation and metric did not breach on confirmation"
		return r
	}
	r.Status, r.Reason, r.Findings = GateRegression, "same operation and metric exceeded policy twice", confirmed
	return r
}

func median(series []float64) float64 {
	slices.Sort(series)
	i := len(series) / 2
	if len(series)%2 == 1 {
		return series[i]
	}
	return (series[i-1] + series[i]) / 2
}

func (c GateConfig) find(candidate GateSample, history []GateSample) []GateFinding {
	var out []GateFinding
	labels := make([]string, 0, len(c.Operations))
	for _, label := range c.Operations {
		labels = append(labels, label)
	}
	slices.Sort(labels)
	for _, label := range labels {
		got := candidate.Operations[label]
		for _, metric := range []struct {
			name      string
			value     func(Summary) float64
			threshold func(float64) float64
		}{
			{"p95_ms", func(s Summary) float64 { return s.P95 }, func(base float64) float64 { return max(c.MinDeltaMS, base*c.MinDeltaPercent/100) }},
			{"error_percent", func(s Summary) float64 { return s.ErrorPercent }, func(float64) float64 { return c.MinErrorPoints }},
		} {
			var values []float64
			for _, sample := range history {
				values = append(values, metric.value(sample.Operations[label]))
			}
			center := median(values)
			peak := values[len(values)-1]
			value := metric.value(got)
			if value > peak && value-center >= metric.threshold(center) {
				out = append(out, GateFinding{Operation: label, Metric: metric.name, Baseline: center, BaselinePeak: peak, Candidate: value, Samples: got.Count})
			}
		}
	}
	return out
}
