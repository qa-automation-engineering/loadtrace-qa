package lab

import (
	"bufio"
	"cmp"
	"context"
	"crypto/rand"
	"database/sql"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

//go:embed engine.js
var engineScript []byte

type Target struct {
	Origin          string            `json:"origin"`
	TelemetryOrigin string            `json:"telemetry_origin,omitempty"`
	BearerEnv       string            `json:"bearer_env,omitempty"`
	Variables       map[string]string `json:"variables,omitempty"`
}

type Engine struct {
	store   *Store
	targets map[string]Target
	binary  string
	version string
	ctx     context.Context
	stop    context.CancelFunc
	done    chan struct{}
	jobs    chan Run
	mu      sync.Mutex
	active  map[string]context.CancelFunc
}

func NewEngine(store *Store, targets map[string]Target, binary string) (*Engine, error) {
	for name, target := range targets {
		if !variableName.MatchString(strings.ReplaceAll(name, "-", "_")) || !validOrigin(target.Origin) ||
			(target.TelemetryOrigin != "" && !validOrigin(target.TelemetryOrigin)) {
			return nil, fmt.Errorf("invalid configured target %q", name)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, binary, "version")
	version, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("k6 version check failed: %w", err)
	}
	worker, stop := context.WithCancel(context.Background())
	engine := &Engine{store: store, targets: targets, binary: binary, version: strings.TrimSpace(string(version)), ctx: worker, stop: stop, done: make(chan struct{}), jobs: make(chan Run, 8), active: map[string]context.CancelFunc{}}
	go engine.loop()
	return engine, nil
}

func (e *Engine) Close() { e.stop(); <-e.done }

func (e *Engine) Queue(req Request, key string) (Run, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.ctx.Err() != nil {
		return Run{}, errors.New("service is shutting down")
	}
	if len(key) > 128 {
		return Run{}, errors.New("idempotency key exceeds 128 bytes")
	}
	if key != "" {
		previous, err := e.store.lookup("SELECT payload FROM runs WHERE idem=?", key)
		if err == nil {
			return previous, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return Run{}, err
		}
	}
	target, ok := e.targets[req.Target]
	if !ok {
		return Run{}, errors.New("select an operator-configured target")
	}
	if !slices.Contains([]string{"ramp", "spike", "stress"}, req.Profile) {
		return Run{}, errors.New("profile must be ramp, spike or stress")
	}
	if req.Rate < 1 || req.Rate > 100 || req.Seconds < 6 || req.Seconds > 120 || len(req.Revision) > 120 || req.MaxP99 < 0 {
		return Run{}, errors.New("limits: 1–100 iterations/s, 6–120 seconds, positive optional p99 threshold, revision ≤120 bytes")
	}
	if req.MaxError != nil && (*req.MaxError < 0 || *req.MaxError > 100) {
		return Run{}, errors.New("error threshold must be between 0 and 100")
	}
	scenario, err := e.scenario(&req)
	if err != nil {
		return Run{}, err
	}
	if len(scenario.Steps)*req.Rate*req.Seconds > 60000 {
		return Run{}, errors.New("request budget exceeds 60000")
	}
	if target.BearerEnv != "" && os.Getenv(target.BearerEnv) == "" {
		return Run{}, errors.New("configured target is missing its bearer secret")
	}
	if len(e.jobs) == cap(e.jobs) {
		return Run{}, errors.New("queue is full")
	}
	uid := make([]byte, 16)
	if _, err = rand.Read(uid); err != nil {
		return Run{}, err
	}
	run := Run{ID: hex.EncodeToString(uid), State: "queued", Config: req, Created: time.Now().UTC(), Engine: e.version, SLA: "not_evaluated"}
	if err = e.store.insert(run, key); err != nil {
		return Run{}, err
	}
	e.jobs <- run
	return run, nil
}

func (e *Engine) scenario(req *Request) (Scenario, error) {
	if req.Demo != "" {
		if req.Target != "demo" || !slices.Contains([]string{"pool", "pool-fixed", "memory", "memory-fixed", "nplus", "nplus-fixed", "loop", "loop-fixed"}, req.Demo) {
			return Scenario{}, errors.New("unknown built-in demo mode")
		}
		s := Scenario{Steps: []Step{{Method: "GET", Path: "/work/" + req.Demo}}}
		err := validateScenario(&s)
		req.Scenario = s.ID
		return s, err
	}
	s, err := e.store.Scenario(req.Scenario)
	if errors.Is(err, sql.ErrNoRows) {
		return s, errors.New("scenario was not found")
	}
	return s, err
}

func (e *Engine) Cancel(id string) (Run, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	r, err := e.store.Run(id)
	if err != nil {
		return r, err
	}
	if cancel := e.active[id]; cancel != nil {
		cancel()
		return r, nil
	}
	if r.State == "queued" {
		at := time.Now().UTC()
		r.State, r.Ended, r.Sequence = "cancelled", &at, r.Sequence+1
		err = e.store.update(r)
	}
	return r, err
}

func (e *Engine) loop() {
	defer close(e.done)
	for e.ctx.Err() == nil {
		select {
		case <-e.ctx.Done():
			return
		case run := <-e.jobs:
			e.handle(run)
		}
	}
}

func (e *Engine) handle(run Run) {
	e.mu.Lock()
	current, err := e.store.Run(run.ID)
	if err != nil || current.State != "queued" {
		e.mu.Unlock()
		return
	}
	start := time.Now().UTC()
	run.State, run.Started, run.Sequence = "running", &start, 1
	if err = e.store.update(run); err != nil {
		e.mu.Unlock()
		log.Print("cannot persist run start: ", err)
		return
	}
	ctx, cancel := context.WithTimeout(e.ctx, time.Duration(run.Config.Seconds+12)*time.Second)
	e.active[run.ID] = cancel
	e.mu.Unlock()
	err = e.execute(ctx, &run)
	e.mu.Lock()
	defer e.mu.Unlock()
	defer delete(e.active, run.ID)
	defer cancel()
	end := time.Now().UTC()
	run.Ended = &end
	run.Sequence++
	switch {
	case e.ctx.Err() != nil:
		run.State = "interrupted"
	case errors.Is(ctx.Err(), context.Canceled):
		run.State = "cancelled"
	case err != nil:
		run.State, run.Error = "failed", err.Error()
	case run.Overall.Count == 0:
		run.State, run.Error = "failed", "no completed HTTP requests recorded"
	case run.Overall.Count == run.Overall.Network:
		run.State, run.Error = "failed", "target returned no HTTP responses"
	default:
		run.State = "completed"
		if run.Config.MaxP99 > 0 || run.Config.MaxError != nil {
			run.SLA = "pass"
			if (run.Config.MaxP99 > 0 && run.Overall.P99 > run.Config.MaxP99) ||
				(run.Config.MaxError != nil && run.Overall.ErrorPercent > *run.Config.MaxError) {
				run.SLA = "fail"
			}
		}
	}
	if err = e.store.update(run); err != nil {
		log.Print("cannot persist run outcome: ", err)
	}
}

type stage struct {
	Duration string `json:"duration"`
	Target   int    `json:"target"`
}

func schedule(req Request) map[string]any {
	seconds := req.Seconds
	a, b := seconds/3, seconds/3
	rate := req.Rate
	stages := []stage{{fmt.Sprintf("%ds", a), rate}, {fmt.Sprintf("%ds", b), rate}, {fmt.Sprintf("%ds", seconds-a-b), rate}}
	switch req.Profile {
	case "spike":
		stages[0].Target = max(1, rate/5)
		stages[2].Target = max(1, rate/5)
	case "stress":
		stages[0].Target = max(1, rate/3)
		stages[1].Target = max(1, rate*2/3)
	}
	return map[string]any{"executor": "ramping-arrival-rate", "startRate": max(1, rate/5), "timeUnit": "1s", "preAllocatedVUs": min(64, max(8, rate)), "maxVUs": 64, "gracefulStop": "4s", "stages": stages}
}

type point struct {
	Type   string
	Metric string
	Data   struct {
		Time  time.Time
		Value float64
		Tags  map[string]string
	}
}

type measuredWindow struct {
	samples
	slowest []RequestSample
}

func (w *measuredWindow) record(ms float64, status, name string) {
	const retained = 10
	if len(w.slowest) == retained && ms <= w.slowest[retained-1].Duration {
		return
	}
	code, _ := strconv.Atoi(status)
	if code < 100 || code > 599 {
		code = 0
	}
	w.slowest = append(w.slowest, RequestSample{Operation: name, Status: code, Duration: ms})
	slices.SortStableFunc(w.slowest, func(left, right RequestSample) int { return cmp.Compare(right.Duration, left.Duration) })
	if len(w.slowest) > retained {
		w.slowest = w.slowest[:retained]
	}
}

type accumulator struct {
	all             samples
	windows         map[time.Time]*measuredWindow
	operations      map[string]*samples
	captureFailures int
}

func (a *accumulator) ingest(p point) {
	if p.Type != "Point" {
		return
	}
	switch p.Metric {
	case "http_req_duration":
		at := p.Data.Time.UTC().Truncate(time.Second)
		window := a.windows[at]
		if window == nil {
			window = &measuredWindow{}
			a.windows[at] = window
		}
		name := p.Data.Tags["name"]
		operation := a.operations[name]
		if operation == nil {
			operation = &samples{}
			a.operations[name] = operation
		}
		for _, s := range []*samples{&a.all, &window.samples, operation} {
			s.add(p.Data.Value, p.Data.Tags["status"])
		}
		window.record(p.Data.Value, p.Data.Tags["status"], name)
	case "dropped_iterations":
		a.all.Dropped += int(p.Data.Value)
	case "loadtrace_capture_failures":
		a.captureFailures += int(p.Data.Value)
	}
}

func (a *accumulator) snapshot(run *Run, elapsed float64) {
	run.Overall = a.all.summary(elapsed)
	run.Windows = make([]Window, 0, len(a.windows))
	for at, window := range a.windows {
		run.Windows = append(run.Windows, Window{At: at, Summary: window.summary(1), Slowest: slices.Clone(window.slowest)})
	}
	slices.SortFunc(run.Windows, func(x, y Window) int { return x.At.Compare(y.At) })
	run.Operations = map[string]Summary{}
	for name, operation := range a.operations {
		run.Operations[name] = operation.summary(elapsed)
	}
	run.Findings = diagnose(run.Observations)
}

func (e *Engine) execute(ctx context.Context, run *Run) error {
	target := e.targets[run.Config.Target]
	sc, err := e.scenario(&run.Config)
	if err != nil {
		return err
	}
	dir, err := os.MkdirTemp("", "loadtrace-run-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	data, err := json.Marshal(map[string]any{"origin": target.Origin, "seed": run.Config.Seed, "steps": sc.Steps, "schedule": schedule(run.Config), "variables": target.Variables})
	if err != nil {
		return err
	}
	if err = os.WriteFile(filepath.Join(dir, "config.json"), data, 0600); err != nil {
		return err
	}
	if err = os.WriteFile(filepath.Join(dir, "engine.js"), engineScript, 0600); err != nil {
		return err
	}
	outputPath := filepath.Join(dir, "points.ndjson")
	f, err := os.OpenFile(outputPath, os.O_CREATE|os.O_RDONLY, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	if run.Config.Demo != "" {
		if err = resetDemo(ctx, target.Origin); err != nil {
			return err
		}
		target.TelemetryOrigin = target.Origin
	}
	cmd := exec.CommandContext(ctx, e.binary, "run", "--quiet", "--summary-mode=disabled", "--out", "json="+outputPath, "engine.js")
	cmd.Dir = dir
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "K6_NO_USAGE_REPORT=true", "K6_NO_COLOR=true", "K6_LOG_OUTPUT=none"}
	if target.BearerEnv != "" {
		cmd.Env = append(cmd.Env, "LOADTRACE_BEARER="+os.Getenv(target.BearerEnv))
	}
	if err = cmd.Start(); err != nil {
		return err
	}
	defer func() {
		if cmd.ProcessState == nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	}()
	finished := make(chan error, 1)
	go func() { finished <- cmd.Wait() }()
	reader := bufio.NewReader(f)
	a := accumulator{windows: map[time.Time]*measuredWindow{}, operations: map[string]*samples{}}
	start := time.Now()
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	var partial string
	drain := func() error {
		for {
			line, err := reader.ReadString('\n')
			if errors.Is(err, io.EOF) {
				partial += line
				return nil
			}
			if err != nil {
				return err
			}
			var p point
			err = json.Unmarshal([]byte(partial+line), &p)
			partial = ""
			if err != nil {
				return errors.New("invalid k6 metrics stream")
			}
			a.ingest(p)
		}
	}
	defer func() { a.snapshot(run, time.Since(start).Seconds()) }()
	for {
		select {
		case processErr := <-finished:
			if err = drain(); err != nil {
				return err
			}
			recordObservation(ctx, run, target.TelemetryOrigin)
			if processErr != nil {
				return fmt.Errorf("k6 did not complete successfully: %w", processErr)
			}
			if a.captureFailures > 0 {
				return fmt.Errorf("%d iterations could not extract a required value", a.captureFailures)
			}
			return nil
		case <-ticker.C:
			if err = drain(); err != nil {
				_ = cmd.Process.Kill()
				<-finished
				return err
			}
			recordObservation(ctx, run, target.TelemetryOrigin)
			a.snapshot(run, time.Since(start).Seconds())
			run.Sequence++
			if err = e.store.update(*run); err != nil {
				_ = cmd.Process.Kill()
				<-finished
				return errors.New("could not persist metrics")
			}
		}
	}
}

var collectorClient = &http.Client{Timeout: 700 * time.Millisecond, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func resetDemo(ctx context.Context, origin string) error {
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, origin+"/reset", nil)
	if err != nil {
		return err
	}
	response, err := collectorClient.Do(request)
	if err != nil {
		return errors.New("demo service is not reachable")
	}
	defer response.Body.Close()
	if response.StatusCode != 204 {
		return errors.New("demo reset refused")
	}
	return nil
}

func recordObservation(ctx context.Context, run *Run, origin string) {
	if origin == "" {
		return
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, origin+"/observe", nil)
	if err != nil {
		return
	}
	resp, err := collectorClient.Do(req)
	if err != nil {
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return
	}
	var observation Observation
	if err = json.NewDecoder(io.LimitReader(resp.Body, 8192)).Decode(&observation); err != nil {
		return
	}
	if observation.At.IsZero() || time.Since(observation.At).Abs() > 5*time.Second {
		return
	}
	for event := range observation.LogEvents {
		if !slices.Contains([]string{"pool_queue_full", "slow_query", "connection_timeout"}, event) {
			delete(observation.LogEvents, event)
		}
	}
	observation.ID = fmt.Sprintf("obs-%03d", len(run.Observations)+1)
	run.Observations = append(run.Observations, observation)
}
