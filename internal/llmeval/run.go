package llmeval

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
)

type Budget struct {
	MinCorrectPercent *float64 `json:"min_correct_percent,omitempty"`
	P95FullMS         *float64 `json:"max_p95_full_ms,omitempty"`
	P95TTFTMS         *float64 `json:"max_p95_ttft_ms,omitempty"`
	MeanTokens        *float64 `json:"max_mean_tokens,omitempty"`
	MaxErrorsPercent  *float64 `json:"max_errors_percent,omitempty"`
	QualityDropPP     *float64 `json:"max_quality_drop_pp,omitempty"`
	TTFTIncreasePC    *float64 `json:"max_ttft_increase_percent,omitempty"`
	LatencyIncreasePC *float64 `json:"max_latency_increase_percent,omitempty"`
	TokensIncreasePC  *float64 `json:"max_tokens_increase_percent,omitempty"`
}
type Pricing struct {
	Currency         string  `json:"currency"`
	Version          string  `json:"version"`
	InputPerMillion  float64 `json:"input_per_million"`
	OutputPerMillion float64 `json:"output_per_million"`
}
type Config struct {
	Schema            int      `json:"schema"`
	Environment       string   `json:"environment"`
	Stream            bool     `json:"stream"`
	StreamUsage       bool     `json:"stream_usage,omitempty"`
	Rate              int      `json:"rate"`
	Concurrency       int      `json:"concurrency"`
	RepeatPerCase     int      `json:"attempts_per_case"`
	TimeoutMS         int      `json:"timeout_ms"`
	Temperature       float64  `json:"temperature"`
	MaxTokens         int      `json:"max_tokens"`
	Seed              int      `json:"seed"`
	HistoryRequired   bool     `json:"history_required"`
	AllowModelChange  bool     `json:"allow_model_change"`
	MinLatencySamples int      `json:"min_latency_samples,omitempty"`
	MinCoveragePct    float64  `json:"min_coverage_percent"`
	CachePolicy       string   `json:"cache_policy"`
	Policies          Budget   `json:"budgets"`
	Pricing           *Pricing `json:"pricing,omitempty"`
}

func (c Config) Validate(n int) error {
	if c.Schema != 1 || !identifier.MatchString(c.Environment) || !identifier.MatchString(c.CachePolicy) ||
		c.Rate < 1 || c.Rate > 100 || c.Concurrency < 1 || c.Concurrency > 64 || c.RepeatPerCase < 1 || c.RepeatPerCase > 100 ||
		c.TimeoutMS < 100 || c.TimeoutMS > 60000 || !finite(c.Temperature) || c.Temperature > 2 ||
		c.MaxTokens < 1 || c.MaxTokens > 8192 || !finite(c.MinCoveragePct) || c.MinCoveragePct < 50 || c.MinCoveragePct > 100 ||
		n < 1 || n > 500 || (c.StreamUsage && !c.Stream) || (!c.Stream && (c.Policies.P95TTFTMS != nil || c.Policies.TTFTIncreasePC != nil)) ||
		(c.MinLatencySamples != 0 && (c.MinLatencySamples < 100 || c.MinLatencySamples > 5000)) {
		return errors.New("invalid LLM configuration or execution bounds")
	}
	attempts := n * c.RepeatPerCase
	if attempts > 5000 || attempts*c.MaxTokens*2 > 2_000_000 || attempts > c.Rate*300 {
		return errors.New("candidate plus confirmation exceeds request, output token or scheduling limit")
	}
	b := c.Policies
	count := 0
	for _, v := range []*float64{b.MinCorrectPercent, b.MaxErrorsPercent, b.QualityDropPP} {
		if v != nil {
			count++
			if !finite(*v) || *v > 100 {
				return errors.New("invalid percentage budget")
			}
		}
	}
	for _, v := range []*float64{b.P95FullMS, b.P95TTFTMS, b.MeanTokens, b.LatencyIncreasePC, b.TTFTIncreasePC, b.TokensIncreasePC} {
		if v != nil {
			count++
			if !finite(*v) {
				return errors.New("invalid budget")
			}
		}
	}
	if count == 0 {
		return errors.New("configure at least one budget")
	}
	if c.Pricing != nil && (!identifier.MatchString(c.Pricing.Version) ||
		len(c.Pricing.Currency) != 3 || strings.Trim(c.Pricing.Currency, "ABCDEFGHIJKLMNOPQRSTUVWXYZ") != "" ||
		!finite(c.Pricing.InputPerMillion) || !finite(c.Pricing.OutputPerMillion) ||
		c.Pricing.InputPerMillion > 1_000_000 || c.Pricing.OutputPerMillion > 1_000_000) {
		return errors.New("invalid price card")
	}
	return nil
}
func (c Config) latencySamples() int { return max(100, c.MinLatencySamples) }

func finite(v float64) bool { return v >= 0 && !math.IsInf(v, 0) }

type Attempt struct {
	CaseID   string    `json:"case_id"`
	Category string    `json:"category"`
	Round    int       `json:"round"`
	Status   string    `json:"status"`
	Reason   string    `json:"reason,omitempty"`
	FullMS   *float64  `json:"full_ms,omitempty"`
	TTFTMS   *float64  `json:"ttft_ms,omitempty"`
	Usage    *Usage    `json:"usage,omitempty"`
	Failures []Failure `json:"failures,omitempty"`
}
type Run struct {
	Schema      int       `json:"schema"`
	ID          string    `json:"id"`
	CreatedAt   time.Time `json:"created_at"`
	Revision    string    `json:"revision"`
	TargetID    string    `json:"target_id"`
	Model       string    `json:"model"`
	Fingerprint string    `json:"fingerprint"`
	CorpusHash  string    `json:"corpus_sha256"`
	PlannedRate int       `json:"planned_rate"`
	Admitted    int       `json:"admitted"`
	WindowMS    float64   `json:"admission_window_ms"`
	Attempts    []Attempt `json:"attempts"`
}

func sha(raw []byte) string { return fmt.Sprintf("%x", sha256.Sum256(raw)) }
func sortedCases(cases []Case) []Case {
	s := slices.Clone(cases)
	slices.SortFunc(s, func(a, b Case) int { return strings.Compare(a.ID, b.ID) })
	return s
}
func CorpusHash(cases []Case) string { raw, _ := json.Marshal(sortedCases(cases)); return sha(raw) }
func Fingerprint(c Config, target, corpus string) string {
	c.Policies = Budget{}
	c.Pricing = nil
	c.HistoryRequired = false
	c.AllowModelChange = false
	c.MinCoveragePct = 0
	c.MinLatencySamples = 0
	raw, _ := json.Marshal(struct {
		Contract       string
		Config         Config
		Target, Corpus string
	}{"chat-completions-v1", c, target, corpus})
	return sha(raw)
}

var modelID = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._:/-]{0,127}$`)

func safeModel(model string) bool { return modelID.MatchString(model) }

type Runner struct {
	config   Config
	target   *url.URL
	targetID string
	token    string
}

func NewRunner(config Config, endpoint, targetID, token string, allowRemote bool) (*Runner, error) {
	if !identifier.MatchString(targetID) {
		return nil, errors.New("target ID must be a non-sensitive identifier")
	}
	u, err := validateEndpoint(endpoint, allowRemote)
	if err != nil {
		return nil, err
	}
	return &Runner{config, u, targetID, token}, nil
}

func (r *Runner) Run(ctx context.Context, cases []Case, model, revision string) (Run, error) {
	if err := r.config.Validate(len(cases)); err != nil {
		return Run{}, err
	}
	if !identifier.MatchString(revision) || !safeModel(model) {
		return Run{}, errors.New("set non-sensitive model and revision identifiers")
	}
	cases = sortedCases(cases)
	n := len(cases) * r.config.RepeatPerCase
	corpus := CorpusHash(cases)
	var id [16]byte
	rand.Read(id[:])
	run := Run{Schema: 1, ID: hex.EncodeToString(id[:]), CreatedAt: time.Now().UTC(), Revision: revision,
		TargetID: r.targetID, Model: model, Fingerprint: Fingerprint(r.config, r.targetID, corpus), CorpusHash: corpus,
		PlannedRate: r.config.Rate, Attempts: make([]Attempt, n)}
	c := client(r.config.Concurrency)
	defer c.CloseIdleConnections()
	slots := make(chan struct{}, r.config.Concurrency)
	done := make(chan struct{}, n)
	interval := time.Second / time.Duration(r.config.Rate)
	start := time.Now()
	for i := range run.Attempts {
		item := cases[i%len(cases)]
		a := Attempt{CaseID: item.ID, Category: item.Category, Round: i/len(cases) + 1, Status: "not_run"}
		planned := start.Add(time.Duration(i) * interval)
		if !waitUntil(ctx, planned) {
			a.Reason = "cancelled"
			run.Attempts[i] = a
			continue
		}
		if time.Since(planned) >= interval {
			a.Reason = "scheduler_late"
			run.Attempts[i] = a
			continue
		}
		select {
		case slots <- struct{}{}:
			run.Admitted++
			go func() {
				run.Attempts[i] = r.execute(ctx, c, item, a, model)
				<-slots
				done <- struct{}{}
			}()
		default:
			a.Reason = "concurrency_limit"
			run.Attempts[i] = a
		}
	}
	run.WindowMS = elapsedMS(start.Add(-interval))
	for i := 0; i < run.Admitted; i++ {
		<-done
	}
	return run, nil
}
func waitUntil(ctx context.Context, when time.Time) bool {
	if ctx.Err() != nil {
		return false
	}
	if duration := time.Until(when); duration > 0 {
		t := time.NewTimer(duration)
		defer t.Stop()
		select {
		case <-t.C:
		case <-ctx.Done():
			return false
		}
	}
	return true
}
func (r *Runner) execute(ctx context.Context, c *http.Client, fixture Case, a Attempt, model string) Attempt {
	ctx, cancel := context.WithTimeout(ctx, time.Duration(r.config.TimeoutMS)*time.Millisecond)
	defer cancel()
	start := time.Now()
	got, err := getOutput(ctx, c, r.target, r.token, r.config, model, fixture.Input)
	if err != nil {
		a.Status, a.Reason = "request_error", err.Error()
		return a
	}
	duration := elapsedMS(start)
	a.FullMS, a.TTFTMS, a.Usage = &duration, got.firstMS, got.usage
	a.Failures = evaluate(fixture, got.content)
	a.Status = "correct"
	if len(a.Failures) != 0 {
		a.Status = "incorrect"
	}
	return a
}
