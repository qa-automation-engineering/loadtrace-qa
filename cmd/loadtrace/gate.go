package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime/debug"
	"strings"
	"time"

	"github.com/qa-automation-engineering/loadtrace-qa/internal/lab"
)

var safeRevision = regexp.MustCompile(`^[a-zA-Z0-9._-]{0,80}$`)
var safeDigest = regexp.MustCompile(`^[0-9a-f]{64}$`)
var routeParameter = regexp.MustCompile(`^\{[a-zA-Z0-9_]+\}$`)
var publicRoute = regexp.MustCompile(`^/[A-Za-z0-9_./-]{0,120}$`)

func belongsToOperation(label string, step lab.Step) bool {
	method, template, ok := strings.Cut(label, " ")
	if !ok || method != step.Method {
		return false
	}
	expected, actual := strings.Split(template, "/"), strings.Split(step.Path, "/")
	if len(expected) != len(actual) {
		return false
	}
	for i, part := range expected {
		if part == actual[i] {
			continue
		}
		if !routeParameter.MatchString(part) || actual[i] == "" {
			return false
		}
	}
	return true
}

func readGateJSON(path string, value any) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	d := json.NewDecoder(io.LimitReader(f, 2<<20))
	d.DisallowUnknownFields()
	if err = d.Decode(value); err != nil {
		return err
	}
	if err = d.Decode(new(any)); err != io.EOF {
		return errors.New("expected exactly one JSON document")
	}
	return nil
}

func writeGateJSON(path string, value any) error {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(data, '\n'), 0600)
}

func loadGateHistory(path string) ([]lab.GateSample, error) {
	if path == "" {
		return nil, nil
	}
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	var history []lab.GateSample
	if !info.IsDir() {
		err = readGateJSON(path, &history)
		return history, err
	}
	entries, err := os.ReadDir(path)
	if err != nil {
		return nil, err
	}
	if len(entries) > 128 {
		return nil, errors.New("baseline directory exceeds 128 files")
	}
	for _, entry := range entries {
		if !entry.Type().IsRegular() || filepath.Ext(entry.Name()) != ".json" {
			continue
		}
		var run lab.GateSample
		if err := readGateJSON(filepath.Join(path, entry.Name()), &run); err != nil {
			return nil, fmt.Errorf("read baseline %s: %w", entry.Name(), err)
		}
		if run.Schema == lab.GateSchema {
			history = append(history, run)
		}
	}
	return history, nil
}

func gateMeasure(c lab.GateConfig, scenario, revision string) (lab.GateSample, error) {
	req := lab.Request{Target: c.Target, Scenario: scenario, Profile: c.Profile, Rate: c.Rate, Seconds: c.Seconds, Seed: c.Seed, Revision: revision}
	body, err := json.Marshal(req)
	if err != nil {
		return lab.GateSample{}, err
	}
	data, err := call(http.MethodPost, "/runs", "application/json", body)
	if err != nil {
		return lab.GateSample{}, err
	}
	var run lab.Run
	if err = json.Unmarshal(data, &run); err != nil {
		return lab.GateSample{}, err
	}
	path, err := resource([]string{"status", run.ID})
	if err != nil {
		return lab.GateSample{}, err
	}
	deadline := time.Now().Add(time.Duration(c.Seconds+25) * time.Second)
	for !run.Terminal() {
		if time.Now().After(deadline) {
			_, _ = call(http.MethodPost, path+"/cancel", "application/json", []byte("{}"))
			return lab.GateSample{}, errors.New("test exceeded gate deadline")
		}
		time.Sleep(500 * time.Millisecond)
		data, err = call(http.MethodGet, path, "", nil)
		if err != nil {
			return lab.GateSample{}, err
		}
		if err = json.Unmarshal(data, &run); err != nil {
			return lab.GateSample{}, err
		}
	}
	return c.Observe(run), nil
}

func gateSummary(result lab.GateResult, bundled bool) string {
	if result.Schema == 2 {
		return budgetMarkdown(result, bundled)
	}
	var out strings.Builder
	fmt.Fprintf(&out, "## LoadTrace QA · %s\n\n%s\n\n", result.Status, result.Reason)
	fmt.Fprintf(&out, "Comparable runs: **%d**.\n\n", len(result.Baseline))
	if len(result.Findings) > 0 {
		out.WriteString("| Operation | Metric | Baseline median | Candidate | Change | Repeat | Requests | Iterated request rate | Candidate p99 |\n|---|---|---:|---:|---:|---:|---:|---:|---:|\n")
		for _, f := range result.Findings {
			again := "—"
			if f.Repeat != nil {
				again = fmt.Sprintf("%.2f", *f.Repeat)
			}
			m := result.Candidate.Operations[f.Operation]
			delta := f.Candidate - f.Baseline
			change := fmt.Sprintf("%+.2f pp", delta)
			if f.Metric == "p95_ms" {
				change = fmt.Sprintf("%+.2f ms", delta)
				if f.Baseline > 0 {
					change += fmt.Sprintf(" (%+.1f%%)", delta/f.Baseline*100)
				}
			}
			fmt.Fprintf(&out, "| `%s` | %s | %.2f | %.2f | %s | %s | %d | %.2f req/s | %.2f ms |\n", f.Operation, f.Metric, f.Baseline, f.Candidate, change, again, f.Samples, m.RPS, m.P99)
		}
	}
	if len(result.Baseline) > 0 {
		out.WriteString("\nBaseline run IDs and revisions are in baseline-used.json.\n")
	}
	out.WriteString("\nDownload the evidence artifact. With LoadTrace and the test service running, use:\n\n```sh\nloadtrace gate --replay ./evidence")
	if !bundled {
		out.WriteString(" --workload ./path/to/original-workload.json")
	}
	out.WriteString(" --output ./replay\n```\n")
	return out.String()
}

// publicReplay builds an OpenAPI document from reviewed, read-only route
// literals. No bytes from the original workload document are copied.
func publicReplay(sc lab.Scenario) ([]byte, error) {
	paths := map[string]map[string]any{}
	for _, step := range sc.Steps {
		if (step.Method != "GET" && step.Method != "HEAD") || step.Body != "" || len(step.Headers)+len(step.Query)+len(step.Capture) != 0 ||
			!publicRoute.MatchString(step.Path) {
			return nil, errors.New("bundling requires reviewed, literal GET/HEAD paths without query, headers, captures or bodies")
		}
		if paths[step.Path] == nil {
			paths[step.Path] = map[string]any{}
		}
		paths[step.Path][strings.ToLower(step.Method)] = map[string]any{}
	}
	raw, err := json.MarshalIndent(map[string]any{"openapi": "3.1.0", "paths": paths}, "", "  ")
	if err != nil {
		return nil, err
	}
	roundTrip, err := lab.Import(raw)
	if err != nil || roundTrip.ID != sc.ID {
		return nil, errors.New("public workload reconstruction would change the scenario")
	}
	return append(raw, '\n'), nil
}

func gateBuild() string {
	revision := "unknown"
	if info, ok := debug.ReadBuildInfo(); ok {
		for _, setting := range info.Settings {
			if setting.Key == "vcs.modified" && setting.Value == "true" {
				return "working-tree"
			}
			if setting.Key == "vcs.revision" && safeRevision.MatchString(setting.Value) {
				revision = setting.Value
			}
		}
	}
	return revision
}

func gateCommand(args []string) (exitCode int, commandErr error) {
	flags := flag.NewFlagSet("gate", flag.ContinueOnError)
	configPath := flags.String("config", "", "trusted gate config JSON")
	workload := flags.String("workload", "", "local OpenAPI, HAR, or Postman file")
	historyPath := flags.String("history", "", "directory of trusted baseline records or a replay baseline array")
	output := flags.String("output", "loadtrace-evidence", "evidence directory")
	mode := flags.String("mode", "observe", "baseline, observe or block")
	revision := flags.String("revision", "", "source revision identifier")
	replay := flags.String("replay", "", "directory of a previous gate's evidence")
	failInsufficient := flags.Bool("fail-insufficient", false, "reject inconclusive results")
	failExecution := flags.Bool("fail-execution", true, "reject execution errors")
	if err := flags.Parse(args); err != nil {
		return 1, err
	}
	if flags.NArg() != 0 || !safeRevision.MatchString(*revision) {
		return 1, errors.New("supply a safe revision identifier")
	}
	var expected string
	if *replay != "" {
		if *configPath != "" || *historyPath != "" || *mode != "observe" {
			return 1, errors.New("replay takes its configuration and history from the evidence package")
		}
		*configPath = filepath.Join(*replay, "replay-config.json")
		*historyPath = filepath.Join(*replay, "baseline-used.json")
		data, err := os.ReadFile(filepath.Join(*replay, "scenario.sha256"))
		if err != nil {
			return 1, err
		}
		expected = strings.TrimSpace(string(data))
		if !safeDigest.MatchString(expected) {
			return 1, errors.New("invalid scenario identity in evidence")
		}
		if *workload == "" {
			*workload = filepath.Join(*replay, "workload.json")
		}
	}
	if *configPath == "" || (*mode != "baseline" && *mode != "observe" && *mode != "block") {
		return 1, errors.New("supply --config and a valid --mode")
	}
	if *workload == "" {
		return 1, errors.New("supply the reviewed workload with --workload")
	}
	if err := os.MkdirAll(*output, 0700); err != nil {
		return 1, err
	}
	var c lab.GateConfig
	if err := readGateJSON(*configPath, &c); err != nil {
		return 1, err
	}
	if err := c.Validate(); err != nil {
		return 1, err
	}
	if c.Schema == 2 && *mode != "baseline" {
		defer func() {
			if commandErr == nil {
				return
			}
			failed := lab.GateResult{Schema: 2, Status: lab.GateError, Reason: "the gate setup could not complete"}
			_ = writeGateJSON(filepath.Join(*output, "gate.json"), failed)
			_ = writeGateHTML(filepath.Join(*output, "report.html"), failed, false)
			_ = os.WriteFile(filepath.Join(*output, "summary.md"), []byte(gateSummary(failed, false)), 0600)
			if !*failExecution {
				fmt.Fprintln(os.Stderr, commandErr)
				exitCode, commandErr = 0, nil
			}
		}()
	}
	if c.Seed == 0 {
		c.Seed = 1
	}
	history, err := loadGateHistory(*historyPath)
	if err != nil {
		return 1, err
	}
	file, err := os.Open(*workload)
	if err != nil {
		return 1, err
	}
	data, err := io.ReadAll(io.LimitReader(file, (1<<20)+1))
	file.Close()
	if err != nil || len(data) > 1<<20 {
		return 1, errors.New("could not read workload or it exceeds 1 MiB")
	}
	scenario, err := lab.Import(data)
	if err != nil {
		return 1, err
	}
	if expected != "" && scenario.ID != expected {
		return 1, errors.New("workload does not match the recorded scenario")
	}
	if len(c.Operations) != len(scenario.Steps) {
		return 1, errors.New("declare one normalized route for every workload step")
	}
	for i, step := range scenario.Steps {
		if label := c.Operations[fmt.Sprintf("step-%d", i+1)]; !belongsToOperation(label, step) {
			return 1, errors.New("configured label must match the HTTP method and route of its workload step")
		}
	}
	var bundled []byte
	if c.IncludePublicWorkload {
		bundled, err = publicReplay(scenario)
		if err != nil {
			return 1, err
		}
	}
	imported, err := call(http.MethodPost, "/import", "application/yaml", data)
	var accepted lab.Scenario
	if err == nil {
		err = json.NewDecoder(bytes.NewReader(imported)).Decode(&accepted)
	}
	if err != nil || accepted.ID != scenario.ID {
		return 1, errors.New("runner rejected workload or uses a different scenario normalization")
	}
	candidate, err := gateMeasure(c, scenario.ID, *revision)
	result := c.Evaluate(candidate, history, nil)
	if err != nil {
		result.Status, result.Reason = lab.GateError, "candidate could not be collected from the runner"
	}
	if *mode == "baseline" {
		if result.Status == lab.GateError {
			return 1, errors.New(result.Reason)
		}
		if !c.BaselineEligible(candidate) {
			return 1, errors.New("baseline run has insufficient coverage, dropped iterations, or an invalid identity")
		}
		if err := writeGateJSON(filepath.Join(*output, "baseline.json"), candidate); err != nil {
			return 1, err
		}
		fmt.Printf("Baseline recorded: %s\n", candidate.ID)
		return 0, nil
	}
	if result.NeedsRepeat {
		second, e := gateMeasure(c, scenario.ID, *revision)
		if e != nil {
			result.Status, result.Reason, result.NeedsRepeat = lab.GateError, "confirmation could not be collected from the runner", false
		} else {
			result = c.Evaluate(candidate, history, &second)
		}
	}
	normalizedConfig, err := json.Marshal(c)
	if err != nil {
		return 1, err
	}
	build := map[string]string{
		"loadtrace_build": gateBuild(), "scenario": scenario.ID,
		"policy_sha256":        fmt.Sprintf("%x", sha256.Sum256(normalizedConfig)),
		"application_revision": *revision, "k6": candidate.Engine,
	}
	if safeDigest.MatchString(os.Getenv("LOADTRACE_ACTION_REVISION")) || regexp.MustCompile(`^[a-f0-9]{40}$`).MatchString(os.Getenv("LOADTRACE_ACTION_REVISION")) {
		build["loadtrace_build"] = os.Getenv("LOADTRACE_ACTION_REVISION")
	}
	if runID := os.Getenv("GITHUB_RUN_ID"); regexp.MustCompile(`^[0-9]+$`).MatchString(runID) {
		if repo := os.Getenv("GITHUB_REPOSITORY"); regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`).MatchString(repo) {
			build["workflow_run"] = "https://github.com/" + repo + "/actions/runs/" + runID
		}
	}
	if err := writeGateHTML(filepath.Join(*output, "report.html"), result, bundled != nil); err != nil {
		return 1, err
	}
	selected := result.Baseline
	if selected == nil {
		selected = []lab.GateSample{}
	}
	for _, v := range []struct {
		name    string
		content any
	}{
		{"gate.json", result}, {"baseline-used.json", selected}, {"replay-config.json", c},
		{"build.json", build},
	} {
		if err := writeGateJSON(filepath.Join(*output, v.name), v.content); err != nil {
			return 1, err
		}
	}
	if err := os.WriteFile(filepath.Join(*output, "scenario.sha256"), []byte(scenario.ID+"\n"), 0600); err != nil {
		return 1, err
	}
	if bundled != nil {
		if err := os.WriteFile(filepath.Join(*output, "workload.json"), bundled, 0600); err != nil {
			return 1, err
		}
	}
	if err := os.WriteFile(filepath.Join(*output, "summary.md"), []byte(gateSummary(result, bundled != nil)), 0600); err != nil {
		return 1, err
	}
	fmt.Printf("%s: %s\n", result.Status, result.Reason)
	switch result.Status {
	case lab.GateRegression:
		if *mode == "block" {
			return 2, nil
		}
	case lab.GateInsufficient:
		if *failInsufficient && (result.Schema != 2 || (*mode == "block" && result.RequiredInsufficient)) {
			return 3, nil
		}
	case lab.GateError:
		if *failExecution {
			return 1, nil
		}
	}
	return 0, nil
}
