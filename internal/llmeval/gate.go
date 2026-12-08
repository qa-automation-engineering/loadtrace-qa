package llmeval

import (
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

type Stats struct {
	Planned            int      `json:"planned"`
	Correct            int      `json:"correct"`
	Incorrect          int      `json:"incorrect"`
	RequestErrors      int      `json:"request_errors"`
	NotRun             int      `json:"not_run"`
	EvaluationErrors   int      `json:"evaluation_errors"`
	AccuracyAllPct     float64  `json:"accuracy_all_percent"`
	AccuracyCheckedPct *float64 `json:"accuracy_checked_percent,omitempty"`
	P50FullMS          *float64 `json:"p50_full_ms,omitempty"`
	P95FullMS          *float64 `json:"p95_full_ms,omitempty"`
	P50TTFTMS          *float64 `json:"p50_ttft_ms,omitempty"`
	P95TTFTMS          *float64 `json:"p95_ttft_ms,omitempty"`
	TTFTRunCount       int      `json:"ttft_sample_count"`
	UsageCount         int      `json:"usage_count"`
	InputTokens        int64    `json:"input_tokens"`
	OutputTokens       int64    `json:"output_tokens"`
	MeanTokens         *float64 `json:"mean_tokens,omitempty"`
	EstimatedTotal     *float64 `json:"estimated_cost,omitempty"`
	EstimatedPer1000   *float64 `json:"estimated_cost_per_1000,omitempty"`
}

func pct(n, total int) float64 {
	if total == 0 {
		return 0
	}
	return float64(n) * 100 / float64(total)
}
func completed(a Attempt) bool { return a.Status == "correct" || a.Status == "incorrect" }
func percentile(values []float64, percent int) *float64 {
	if len(values) == 0 {
		return nil
	}
	slices.Sort(values)
	index := (len(values)*percent+99)/100 - 1
	return &values[index]
}
func Summarize(attempts []Attempt, price *Pricing) Stats {
	s := Stats{Planned: len(attempts)}
	var full, first []float64
	for _, a := range attempts {
		switch a.Status {
		case "correct":
			s.Correct++
		case "incorrect":
			s.Incorrect++
		case "request_error":
			s.RequestErrors++
		case "not_run":
			s.NotRun++
		default:
			s.EvaluationErrors++
		}
		if !completed(a) {
			continue
		}
		if a.FullMS != nil {
			full = append(full, *a.FullMS)
		}
		if a.TTFTMS != nil {
			first = append(first, *a.TTFTMS)
		}
		if a.Usage != nil {
			s.UsageCount++
			s.InputTokens += a.Usage.Input
			s.OutputTokens += a.Usage.Output
		}
	}
	s.AccuracyAllPct = pct(s.Correct, s.Planned)
	if s.Correct+s.Incorrect > 0 {
		accuracy := pct(s.Correct, s.Correct+s.Incorrect)
		s.AccuracyCheckedPct = &accuracy
	}
	s.P50FullMS, s.P95FullMS = percentile(full, 50), percentile(full, 95)
	s.P50TTFTMS, s.P95TTFTMS = percentile(first, 50), percentile(first, 95)
	s.TTFTRunCount = len(first)
	if s.UsageCount > 0 {
		mean := float64(s.InputTokens+s.OutputTokens) / float64(s.UsageCount)
		s.MeanTokens = &mean
		if price != nil && s.UsageCount == s.Correct+s.Incorrect && s.RequestErrors == 0 && s.EvaluationErrors == 0 && s.NotRun == 0 {
			cost := (float64(s.InputTokens)*price.InputPerMillion + float64(s.OutputTokens)*price.OutputPerMillion) / 1e6
			scaled := cost * 1000 / float64(s.UsageCount)
			s.EstimatedTotal, s.EstimatedPer1000 = &cost, &scaled
		}
	}
	return s
}

type Finding struct {
	Code     string   `json:"code"`
	Actual   *float64 `json:"actual,omitempty"`
	Limit    *float64 `json:"limit,omitempty"`
	CaseID   string   `json:"case_id,omitempty"`
	RuleID   string   `json:"rule_id,omitempty"`
	Category string   `json:"category,omitempty"`
}
type Decision struct {
	Verdict  string    `json:"verdict"`
	Missing  []string  `json:"missing,omitempty"`
	Findings []Finding `json:"findings,omitempty"`
}
type Report struct {
	Schema            int              `json:"schema"`
	Verdict           string           `json:"verdict"`
	Mode              string           `json:"mode"`
	HistoryStatus     string           `json:"history_status"`
	Candidate         Run              `json:"candidate"`
	Baseline          *Run             `json:"baseline,omitempty"`
	Confirmation      *Run             `json:"confirmation,omitempty"`
	CandidateStats    Stats            `json:"candidate_stats"`
	BaselineStats     *Stats           `json:"baseline_stats,omitempty"`
	ConfirmationStats *Stats           `json:"confirmation_stats,omitempty"`
	Categories        map[string]Group `json:"categories"`
	Configuration     Config           `json:"configuration"`
	PolicySHA         string           `json:"policy_sha256"`
	BaselineSHA       string           `json:"trusted_baseline_sha256,omitempty"`
	Reproduction      string           `json:"reproduction"`
	Initial           Decision         `json:"initial"`
	Repeat            *Decision        `json:"repeat,omitempty"`
	Pricing           *Pricing         `json:"pricing,omitempty"`
}

type Group struct {
	Candidate       Stats    `json:"candidate"`
	Baseline        *Stats   `json:"baseline,omitempty"`
	NewFailingCases []string `json:"new_failing_cases,omitempty"`
}

var runID = regexp.MustCompile(`^[a-f0-9]{32}$`)

func ValidateBaseline(c Config, v Run, cases []Case, targetID string) error {
	corpus := CorpusHash(cases)
	if v.Schema != 1 || !runID.MatchString(v.ID) || v.CreatedAt.IsZero() || !identifier.MatchString(v.Revision) ||
		!safeModel(v.Model) || v.TargetID != targetID || v.CorpusHash != corpus || v.Fingerprint != Fingerprint(c, targetID, corpus) ||
		v.PlannedRate != c.Rate || v.Admitted < 0 || !finite(v.WindowMS) || v.WindowMS == 0 || len(v.Attempts) != len(cases)*c.RepeatPerCase {
		return fmt.Errorf("incompatible measurement metadata")
	}
	sorted := sortedCases(cases)
	admitted := 0
	for i, a := range v.Attempts {
		item := sorted[i%len(sorted)]
		if a.CaseID != item.ID || a.Category != item.Category || a.Round != i/len(sorted)+1 {
			return fmt.Errorf("incompatible measurement coverage")
		}
		if a.Status != "not_run" {
			admitted++
		}
		switch a.Status {
		case "correct", "incorrect", "request_error", "not_run", "evaluation_error":
		default:
			return fmt.Errorf("invalid attempt status")
		}
		if completed(a) != (a.FullMS != nil) || (a.FullMS != nil && !finite(*a.FullMS)) ||
			(a.TTFTMS != nil && (a.FullMS == nil || !finite(*a.TTFTMS) || *a.TTFTMS > *a.FullMS)) ||
			(!completed(a) && (a.Usage != nil || len(a.Failures) != 0)) ||
			(completed(a) && ((a.Status == "correct") != (len(a.Failures) == 0))) ||
			(a.Reason != "" && !identifier.MatchString(a.Reason)) {
			return fmt.Errorf("invalid attempt metrics")
		}
		if a.Usage != nil && (a.Usage.Input < 0 || a.Usage.Output < 0 || a.Usage.Input > 10_000_000 || a.Usage.Output > 10_000_000 ||
			a.Usage.Input+a.Usage.Output != a.Usage.Total) {
			return fmt.Errorf("invalid attempt usage")
		}
		seen := map[string]bool{}
		for _, f := range a.Failures {
			if seen[f.Rule] || !identifier.MatchString(f.Reason) {
				return fmt.Errorf("invalid rule failure")
			}
			seen[f.Rule] = true
			if !slices.ContainsFunc(item.Checks, func(r Rule) bool { return r.ID == f.Rule && r.Path == f.Path && r.Critical == f.Critical }) {
				return fmt.Errorf("failure must reference an approved rule")
			}
		}
	}
	if admitted != v.Admitted {
		return fmt.Errorf("measurement admissions do not tally")
	}
	return nil
}

func comparable(c Config, v, b Run) bool {
	if v.ID == b.ID || v.Fingerprint != b.Fingerprint || (!c.AllowModelChange && v.Model != b.Model) ||
		v.Admitted == 0 || b.Admitted == 0 || v.WindowMS <= 0 || b.WindowMS <= 0 {
		return false
	}
	a, z := float64(v.Admitted)/v.WindowMS, float64(b.Admitted)/b.WindowMS
	return math.Abs(a-z)/z <= 0.10
}

func coverage(run Run, c Config) bool {
	st := Summarize(run.Attempts, nil)
	if st.Planned == 0 || st.EvaluationErrors > 0 || pct(st.Correct+st.Incorrect, st.Planned) < c.MinCoveragePct {
		return false
	}
	pending := map[string]bool{}
	for _, a := range run.Attempts {
		if completed(a) {
			pending[a.CaseID] = true
		} else if _, ok := pending[a.CaseID]; !ok {
			pending[a.CaseID] = false
		}
	}
	for _, ok := range pending {
		if !ok {
			return false
		}
	}
	return true
}
func key(f Finding) string { return f.Code + "|" + f.CaseID + "|" + f.RuleID + "|" + f.Category }

func BaselineEligible(run Run, config Config) bool {
	return coverage(run, config) && run.Admitted > 0 && run.WindowMS > 0
}

func byCategory(attempts []Attempt) map[string][]Attempt {
	groups := map[string][]Attempt{}
	for _, a := range attempts {
		groups[a.Category] = append(groups[a.Category], a)
	}
	return groups
}

func Assess(c Config, candidate Run, baseline *Run, repeat *Run, mode string) Report {
	r := Report{Schema: 1, Mode: mode, Candidate: candidate, Baseline: baseline, Confirmation: repeat,
		CandidateStats: Summarize(candidate.Attempts, c.Pricing), HistoryStatus: "not_supplied", Pricing: c.Pricing,
		Configuration: c, Categories: map[string]Group{}}
	for label, attempts := range byCategory(candidate.Attempts) {
		r.Categories[label] = Group{Candidate: Summarize(attempts, c.Pricing)}
	}
	if baseline != nil {
		r.HistoryStatus = "incomparable"
		v := Summarize(baseline.Attempts, c.Pricing)
		r.BaselineStats = &v
		if comparable(c, candidate, *baseline) && coverage(*baseline, c) {
			r.HistoryStatus = "comparable"
		}
	}
	if r.HistoryStatus == "comparable" {
		for category, attempts := range byCategory(baseline.Attempts) {
			group := r.Categories[category]
			initial := Summarize(attempts, c.Pricing)
			group.Baseline = &initial
			r.Categories[category] = group
		}
		failures := map[string]map[string]bool{}
		for i, item := range candidate.Attempts {
			if item.Status == "incorrect" && baseline.Attempts[i].Status == "correct" {
				if failures[item.Category] == nil {
					failures[item.Category] = map[string]bool{}
				}
				failures[item.Category][item.CaseID] = true
			}
		}
		for label, cases := range failures {
			group := r.Categories[label]
			for id := range cases {
				group.NewFailingCases = append(group.NewFailingCases, id)
			}
			slices.Sort(group.NewFailingCases)
			r.Categories[label] = group
		}
	}

	r.Initial = decide(c, candidate, baseline, r.HistoryStatus)
	r.Verdict = r.Initial.Verdict
	if repeat != nil {
		history := r.HistoryStatus
		if baseline != nil && !comparable(c, *repeat, *baseline) {
			history = "incomparable"
		}
		rr := decide(c, *repeat, baseline, history)
		r.Repeat = &rr
		v := Summarize(repeat.Attempts, c.Pricing)
		r.ConfirmationStats = &v
		r.Verdict = "insufficient_data"
		if r.Initial.Verdict == "execution_error" || rr.Verdict == "execution_error" {
			r.Verdict = "execution_error"
		} else if comparable(c, *repeat, candidate) {
			for _, finding := range r.Initial.Findings {
				if slices.ContainsFunc(rr.Findings, func(x Finding) bool { return key(x) == key(finding) }) {
					r.Verdict = "regression"
					break
				}
			}
		}
	}
	return r
}

func decide(c Config, v Run, b *Run, history string) Decision {
	d := Decision{Verdict: "passed"}
	s := Summarize(v.Attempts, nil)
	if s.EvaluationErrors > 0 || s.Planned == 0 {
		d.Verdict = "execution_error"
		return d
	}
	if s.NotRun > 0 {
		for _, a := range v.Attempts {
			if a.Reason == "cancelled" {
				d.Verdict = "execution_error"
				return d
			}
		}
	}
	missing := func(name string) {
		if !slices.Contains(d.Missing, name) {
			d.Missing = append(d.Missing, name)
		}
	}
	check := func(code string, value, limit *float64, lower bool) {
		if limit == nil {
			return
		}
		if value == nil {
			missing(code)
			return
		}
		if (lower && *value < *limit) || (!lower && *value > *limit) {
			d.Findings = append(d.Findings, Finding{Code: code, Actual: value, Limit: limit})
		}
	}
	have := coverage(v, c)
	absolute := c.Policies
	if !have {
		missing("response_coverage")
	}
	quality := &s.AccuracyAllPct
	if !have {
		quality = nil
	}
	check("min_correct_percent", quality, absolute.MinCorrectPercent, true)
	errorsPct := pct(s.RequestErrors, s.Planned)
	check("max_errors_percent", &errorsPct, absolute.MaxErrorsPercent, false)
	full, ttft, tokens := s.P95FullMS, s.P95TTFTMS, s.MeanTokens
	if !have || s.Correct+s.Incorrect < c.latencySamples() {
		full = nil
	}
	if !have || s.TTFTRunCount < c.latencySamples() || pct(s.TTFTRunCount, s.Planned) < c.MinCoveragePct {
		ttft = nil
	}
	if !have || pct(s.UsageCount, s.Planned) < c.MinCoveragePct {
		tokens = nil
	}
	check("max_p95_full_ms", full, absolute.P95FullMS, false)
	check("max_p95_ttft_ms", ttft, absolute.P95TTFTMS, false)
	check("max_mean_tokens", tokens, absolute.MeanTokens, false)
	wantsHistory := c.HistoryRequired || absolute.QualityDropPP != nil || absolute.LatencyIncreasePC != nil || absolute.TTFTIncreasePC != nil || absolute.TokensIncreasePC != nil
	if wantsHistory && history != "comparable" {
		missing("trusted_history")
	}
	if history == "comparable" && have {
		before := Summarize(b.Attempts, nil)
		drop := before.AccuracyAllPct - s.AccuracyAllPct
		check("max_quality_drop_pp", &drop, absolute.QualityDropPP, false)
		if absolute.QualityDropPP != nil {
			oldGroups := byCategory(b.Attempts)
			newGroups := byCategory(v.Attempts)
			var labels []string
			for label := range newGroups {
				labels = append(labels, label)
			}
			slices.Sort(labels)
			for _, label := range labels {
				now, old := newGroups[label], oldGroups[label]
				if !coverage(Run{Attempts: now}, c) || !coverage(Run{Attempts: old}, c) {
					missing("category_coverage:" + label)
					continue
				}
				drop := Summarize(old, nil).AccuracyAllPct - Summarize(now, nil).AccuracyAllPct
				if drop > *absolute.QualityDropPP {
					d.Findings = append(d.Findings, Finding{Code: "category_quality_drop_pp", Category: label, Actual: &drop, Limit: absolute.QualityDropPP})
				}
			}
		}

		a, z := pairs(v, *b, func(m Attempt) bool { return completed(m) && m.FullMS != nil })
		cs, bs := Summarize(a, nil), Summarize(z, nil)
		var latency *float64
		if len(a) >= c.latencySamples() && pct(len(a), s.Planned) >= c.MinCoveragePct {
			latency = relative(cs.P95FullMS, bs.P95FullMS)
		}
		check("max_latency_increase_percent", latency, absolute.LatencyIncreasePC, false)
		if absolute.TTFTIncreasePC != nil {
			a, z := pairs(v, *b, func(m Attempt) bool { return completed(m) && m.TTFTMS != nil })
			var first *float64
			if len(a) >= c.latencySamples() && pct(len(a), s.Planned) >= c.MinCoveragePct {
				first = relative(Summarize(a, nil).P95TTFTMS, Summarize(z, nil).P95TTFTMS)
			}
			check("max_ttft_increase_percent", first, absolute.TTFTIncreasePC, false)
		}

		a, z = pairs(v, *b, func(m Attempt) bool { return completed(m) && m.Usage != nil })
		cs, bs = Summarize(a, nil), Summarize(z, nil)
		var increase *float64
		if pct(len(a), s.Planned) >= c.MinCoveragePct && len(a) > 0 {
			increase = relative(cs.MeanTokens, bs.MeanTokens)
		}
		check("max_tokens_increase_percent", increase, absolute.TokensIncreasePC, false)
	}
	seen := map[string]bool{}
	for i, a := range v.Attempts {
		for _, f := range a.Failures {
			if !f.Critical {
				continue
			}
			if history == "comparable" && (!completed(b.Attempts[i]) ||
				slices.ContainsFunc(b.Attempts[i].Failures, func(before Failure) bool { return before.Rule == f.Rule })) {
				continue
			}
			if history != "comparable" && (b != nil || wantsHistory) {
				missing("critical_history")
				continue
			}
			found := Finding{Code: "critical_check", CaseID: a.CaseID, RuleID: f.Rule}
			if !seen[key(found)] {
				seen[key(found)] = true
				d.Findings = append(d.Findings, found)
			}
		}
	}
	if len(d.Findings) > 0 {
		d.Verdict = "confirmation_needed"
	} else if len(d.Missing) > 0 {
		d.Verdict = "insufficient_data"
	}
	return d
}

func relative(now, base *float64) *float64 {
	if now == nil || base == nil || *base <= 0 {
		return nil
	}
	value := (*now - *base) * 100 / *base
	return &value
}
func pairs(v, b Run, accept func(Attempt) bool) (a, z []Attempt) {
	for i, m := range v.Attempts {
		previous := b.Attempts[i]
		if accept(m) && accept(previous) {
			a, z = append(a, m), append(z, previous)
		}
	}
	return a, z
}

func display(v *float64) string {
	if v == nil {
		return "—"
	}
	return strconv.FormatFloat(*v, 'f', 2, 64)
}

func Markdown(r Report) string {
	var w strings.Builder
	fmt.Fprintf(&w, "## LoadTrace QA · LLM evaluation\n\n**Verdict:** `%s` · mode `%s` · history `%s`\n\n", r.Verdict, r.Mode, r.HistoryStatus)
	w.WriteString("| Run | Correct / planned | Correct / checked | Request errors | Not run | p95 full (ms) | p95 first text (ms) | Mean tokens | Usage measured |\n|---|---:|---:|---:|---:|---:|---:|---:|---:|\n")
	row := func(label string, s Stats) {
		fmt.Fprintf(&w, "| %s | %d/%d | %d/%d | %d | %d | %s | %s | %s | %d/%d |\n", label, s.Correct, s.Planned, s.Correct, s.Correct+s.Incorrect, s.RequestErrors, s.NotRun, display(s.P95FullMS), display(s.P95TTFTMS), display(s.MeanTokens), s.UsageCount, s.Correct+s.Incorrect)
	}
	if r.BaselineStats != nil {
		row("Baseline", *r.BaselineStats)
	}
	row("Candidate", r.CandidateStats)
	if r.ConfirmationStats != nil {
		row("Confirmation", *r.ConfirmationStats)
	}
	printDecision := func(label string, d Decision) {
		for _, f := range d.Findings {
			if f.CaseID != "" {
				fmt.Fprintf(&w, "- %s: case `%s`, check `%s` failed.\n", label, f.CaseID, f.RuleID)
			} else {
				fmt.Fprintf(&w, "- %s: `%s` %s measured %s, limit %s.\n", label, f.Code, f.Category, display(f.Actual), display(f.Limit))
			}
		}
		for _, m := range d.Missing {
			fmt.Fprintf(&w, "- %s: insufficient data for `%s`.\n", label, m)
		}
	}
	w.WriteString("\n| Category | Baseline correct / planned | Candidate correct / planned | New failing cases |\n|---|---:|---:|---|\n")
	var labels []string
	for label := range r.Categories {
		labels = append(labels, label)
	}
	slices.Sort(labels)
	for _, label := range labels {
		g := r.Categories[label]
		base, failures := "—", "—"
		if g.Baseline != nil {
			base = fmt.Sprintf("%d/%d", g.Baseline.Correct, g.Baseline.Planned)
		}
		if len(g.NewFailingCases) > 0 {
			failures = "`" + strings.Join(g.NewFailingCases, "`, `") + "`"
		}
		fmt.Fprintf(&w, "| %s | %s | %d/%d | %s |\n", label, base, g.Candidate.Correct, g.Candidate.Planned, failures)
	}

	w.WriteByte('\n')
	printDecision("Candidate", r.Initial)
	if r.Repeat != nil {
		printDecision("Confirmation", *r.Repeat)
	}
	w.WriteString("\nSee `llm-report.json` for per-case rule IDs, error classes and reproducible settings verification. A successful HTTP exchange does not guarantee a correct answer.\n")
	return w.String()
}
