package lab

import (
	"errors"
	"fmt"
	"math"
	"slices"
)

type GateControl string

const (
	GateOff      GateControl = "off"
	GateAdvisory GateControl = "advisory"
	GateRequired GateControl = "required"
)

type GateBudget struct {
	P95MS        *float64 `json:"p95_ms,omitempty"`
	P99MS        *float64 `json:"p99_ms,omitempty"`
	ErrorPercent *float64 `json:"error_percent,omitempty"`
}

type GateCheck struct {
	Status GateStatus     `json:"status"`
	Policy GateControl    `json:"policy"`
	Reason string         `json:"reason"`
	Gaps   []GateCoverage `json:"gaps,omitempty"`
}

type GateCoverage struct {
	Operation string `json:"operation"`
	Metric    string `json:"metric"`
	Reason    string `json:"reason"`
}

type budgetMetric struct {
	name    string
	limit   *float64
	value   float64
	minimum int
}

func (b GateBudget) metrics(s Summary, minimum int) [3]budgetMetric {
	return [3]budgetMetric{
		{"p95_ms", b.P95MS, s.P95, minimum},
		{"p99_ms", b.P99MS, s.P99, max(1000, minimum)},
		{"error_percent", b.ErrorPercent, s.ErrorPercent, minimum},
	}
}

// HistoryEnabled reports whether the action must discover trusted baselines.
func (c GateConfig) HistoryEnabled() bool {
	return c.Schema != 2 || c.History != GateOff
}

func (c *GateConfig) validateControls(labels map[string]bool) error {
	if c.Schema == 0 || c.Schema == 1 {
		if c.History != "" || c.Budget != "" || len(c.Budgets) != 0 {
			return errors.New("budget configuration requires schema 2")
		}
		return nil
	}
	if c.Schema != 2 {
		return errors.New("unsupported gate configuration schema")
	}
	if c.History == "" {
		c.History = GateRequired
	}
	if c.Budget == "" {
		c.Budget = GateOff
	}
	for _, control := range []GateControl{c.History, c.Budget} {
		if control != GateOff && control != GateAdvisory && control != GateRequired {
			return errors.New("control must be off, advisory or required")
		}
	}
	if c.History == GateOff && c.Budget == GateOff {
		return errors.New("enable at least one control")
	}
	enabled := c.Budget != GateOff
	if enabled != (len(c.Budgets) > 0) {
		return errors.New("budgets are required exactly when budget control is enabled")
	}
	for operation, budget := range c.Budgets {
		if !labels[operation] || (budget.P95MS == nil && budget.P99MS == nil && budget.ErrorPercent == nil) {
			return fmt.Errorf("budget must name a configured operation and at least one metric: %q", operation)
		}
		for _, metric := range budget.metrics(Summary{}, c.MinSamples) {
			if metric.limit == nil {
				continue
			}
			n := *metric.limit
			if math.IsNaN(n) || math.IsInf(n, 0) || n < 0 ||
				(metric.name != "error_percent" && n == 0) || (metric.name == "error_percent" && n > 100) {
				return fmt.Errorf("invalid %s budget for %q", metric.name, operation)
			}
		}
		if budget.P95MS != nil && budget.P99MS != nil && *budget.P99MS < *budget.P95MS {
			return fmt.Errorf("p99 budget is below p95 budget for %q", operation)
		}
	}
	return nil
}

func (c GateConfig) budgetFindings(s GateSample) ([]GateFinding, []GateCoverage) {
	var findings []GateFinding
	var gaps []GateCoverage
	var labels []string
	for label := range c.Budgets {
		labels = append(labels, label)
	}
	slices.Sort(labels)
	for _, label := range labels {
		m, ok := s.Operations[label]
		for _, metric := range c.Budgets[label].metrics(m, c.MinSamples) {
			if metric.limit == nil {
				continue
			}
			var reason string
			switch {
			case s.Schema != GateSchema || s.ID == "" || s.ComparableKey == "":
				reason = "measurement has no valid identity"
			case s.Dropped != 0 || m.Dropped != 0:
				reason = "load generator dropped iterations"
			case !ok:
				reason = "operation is missing"
			case m.Count < metric.minimum:
				reason = fmt.Sprintf("received %d of %d required requests", m.Count, metric.minimum)
			case m.RPS <= 0 || math.IsNaN(metric.value) || math.IsInf(metric.value, 0) || metric.value < 0 ||
				(metric.name == "error_percent" && metric.value > 100) || (metric.name == "p99_ms" && m.P99 < m.P95):
				reason = "invalid measurement"
			}
			if reason != "" {
				gaps = append(gaps, GateCoverage{label, metric.name, reason})
				continue
			}
			if metric.value > *metric.limit {
				findings = append(findings, GateFinding{Operation: label, Metric: metric.name, Rule: "budget",
					Limit: metric.limit, Candidate: metric.value, Samples: m.Count})
			}
		}
	}
	return findings, gaps
}

func (c GateConfig) checkBudget(candidate GateSample, repeat *GateSample) (GateCheck, []GateFinding, bool) {
	check := GateCheck{Status: GatePassed, Policy: c.Budget, Reason: "all configured budgets met"}
	findings, gaps := c.budgetFindings(candidate)
	check.Gaps = gaps
	if len(gaps) > 0 {
		check.Status, check.Reason = GateInsufficient, "one or more budgets could not be evaluated"
	}
	if len(findings) == 0 {
		return check, findings, false
	}
	check.Status, check.Reason = GateInsufficient, "a budget breach requires confirmation"
	if repeat == nil {
		return check, findings, true
	}
	if candidate.ID == repeat.ID || candidate.ComparableKey != repeat.ComparableKey {
		check.Reason = "budget confirmation has a different workload identity or reuses the candidate run"
		return check, findings, false
	}
	second, repeatGaps := c.budgetFindings(*repeat)
	check.Gaps = append(check.Gaps, repeatGaps...)
	for i, first := range findings {
		for _, again := range second {
			if first.Operation != again.Operation || first.Metric != again.Metric {
				continue
			}
			firstRate := candidate.Operations[first.Operation].RPS
			secondRate := repeat.Operations[first.Operation].RPS
			if math.Abs(firstRate-secondRate) > firstRate*c.RateTolerancePercent/100 {
				check.Gaps = append(check.Gaps, GateCoverage{first.Operation, first.Metric, "confirmation achieved a different request rate"})
				continue
			}
			findings[i].Repeat, findings[i].Confirmed = &again.Candidate, true
			check.Status, check.Reason = GateRegression, "same operation and metric breached a budget twice"
		}
	}
	if check.Status != GateRegression {
		check.Reason = "the same budget breach was not confirmed"
	}
	return check, findings, false
}

func (c GateConfig) Evaluate(candidate GateSample, history []GateSample, repeat *GateSample) GateResult {
	if c.Schema != 2 {
		return c.evaluateHistory(candidate, history, repeat)
	}
	r := GateResult{Schema: 2, Status: GatePassed, Reason: "all enabled controls passed", Candidate: candidate,
		Confirmation: repeat, Budgets: c.Budgets, Controls: map[string]GateCheck{}}
	if candidate.State != "completed" || (repeat != nil && repeat.State != "completed") {
		r.Status, r.Reason = GateError, "candidate or confirmation did not complete"
		return r
	}
	if c.HistoryEnabled() {
		h := c.evaluateHistory(candidate, history, repeat)
		r.Baseline, r.RejectedHistory, r.NeedsRepeat = h.Baseline, h.RejectedHistory, h.NeedsRepeat
		r.Controls["history"] = GateCheck{Status: h.Status, Policy: c.History, Reason: h.Reason}
		for _, f := range h.Findings {
			f.Rule, f.Confirmed = "history", f.Repeat != nil
			r.Findings = append(r.Findings, f)
		}
	}
	if c.Budget != GateOff {
		check, findings, needsRepeat := c.checkBudget(candidate, repeat)
		r.Controls["budget"] = check
		r.Findings = append(r.Findings, findings...)
		r.NeedsRepeat = r.NeedsRepeat || needsRepeat
	}
	for _, check := range r.Controls {
		switch check.Status {
		case GateRegression:
			r.Status, r.Reason = GateRegression, "one or more controls confirmed a breach"
		case GateInsufficient:
			if check.Policy == GateRequired {
				r.RequiredInsufficient = true
			}
			if r.Status != GateRegression {
				r.Status, r.Reason = GateInsufficient, "one or more controls have no conclusive result"
			}
		}
	}
	return r
}
