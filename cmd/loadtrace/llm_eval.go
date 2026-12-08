package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"github.com/qa-automation-engineering/loadtrace-qa/internal/llmeval"
)

type llmOptions struct {
	policy, cases, endpoint, target, model, revision, mode, out string
	baseline, baselineSHA, baselineRevision, corpusSHA          string
	policySHA                                                   string
	allowRemote, strict                                         bool
}

func llmEvalCommand(args []string) (int, error) {
	var o llmOptions
	flags := flag.NewFlagSet("llm-eval", flag.ContinueOnError)
	flags.StringVar(&o.policy, "policy", "", "evaluation policy JSON")
	flags.StringVar(&o.cases, "cases", "", "evaluation cases JSONL")
	flags.StringVar(&o.endpoint, "endpoint", os.Getenv("LOADTRACE_LLM_URL"), "approved Chat Completions endpoint")
	flags.StringVar(&o.target, "target-id", "", "non-sensitive identifier for the test environment")
	flags.StringVar(&o.model, "model", "", "model identifier")
	flags.StringVar(&o.revision, "revision", "", "application, prompt or deployment revision")
	flags.StringVar(&o.mode, "mode", "observe", "observe, block, or baseline")
	flags.StringVar(&o.out, "out", "", "new output directory")
	flags.StringVar(&o.baseline, "baseline", "", "trusted baseline JSON")
	flags.StringVar(&o.baselineSHA, "baseline-sha256", "", "expected digest from the trusted producer")
	flags.StringVar(&o.baselineRevision, "baseline-revision", "", "expected revision from the trusted producer")
	flags.StringVar(&o.policySHA, "policy-sha256", "", "expected policy digest when reproducing a run")
	flags.StringVar(&o.corpusSHA, "corpus-sha256", "", "expected corpus digest when reproducing a run")
	flags.BoolVar(&o.allowRemote, "allow-remote", false, "allow an authorized staging HTTPS endpoint")
	flags.BoolVar(&o.strict, "strict-insufficient", false, "return exit 3 for insufficient data in block mode")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0, nil
		}
		return 1, err
	}
	if flags.NArg() != 0 || o.policy == "" || o.cases == "" || o.out == "" ||
		(o.mode != "observe" && o.mode != "block" && o.mode != "baseline") ||
		(o.strict && o.mode != "block") || (o.mode == "baseline" && o.baseline != "") ||
		(o.baseline == "" && (o.baselineSHA != "" || o.baselineRevision != "")) {
		return 1, errors.New("invalid llm-eval arguments; see loadtrace llm-eval --help")
	}
	if _, err := os.Lstat(o.out); !errors.Is(err, os.ErrNotExist) {
		return 1, errors.New("output must be a new directory")
	}
	var config llmeval.Config
	policy, err := readLLMDocument(o.policy, &config, 64<<10)
	if err != nil {
		return 1, errors.New("invalid policy JSON")
	}
	policySHA := fmt.Sprintf("%x", sha256.Sum256(policy))
	if o.policySHA != "" && o.policySHA != policySHA {
		return 1, errors.New("policy digest does not match the recorded run")
	}
	f, err := os.Open(o.cases)
	if err != nil {
		return 1, errors.New("cannot open cases")
	}
	cases, err := llmeval.LoadCases(f)
	f.Close()
	if err != nil {
		return 1, err
	}
	if err = config.Validate(len(cases)); err != nil {
		return 1, err
	}
	if o.corpusSHA != "" && o.corpusSHA != llmeval.CorpusHash(cases) {
		return 1, errors.New("corpus digest does not match the recorded run")
	}
	baseline, historyIssue := loadLLMBaseline(o, config, cases)
	runner, err := llmeval.NewRunner(config, o.endpoint, o.target, os.Getenv("LOADTRACE_LLM_TOKEN"), o.allowRemote)
	if err != nil {
		return 1, err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	candidate, err := runner.Run(ctx, cases, o.model, o.revision)
	if err != nil {
		return 1, err
	}
	if o.mode == "baseline" {
		if ctx.Err() != nil || !llmeval.BaselineEligible(candidate, config) {
			return 1, errors.New("baseline has insufficient completed or comparable measurements")
		}
		if err = writeLLMArtifacts(o.out, func(dir string) error {
			return writeGateJSON(filepath.Join(dir, "baseline.json"), candidate)
		}); err != nil {
			return 1, err
		}
		fmt.Println("baseline written")
		return 0, nil
	}
	report := llmeval.Assess(config, candidate, baseline, nil, o.mode)
	if report.Verdict == "confirmation_needed" && ctx.Err() == nil {
		second, runErr := runner.Run(ctx, cases, o.model, o.revision)
		if runErr != nil {
			return 1, runErr
		}
		report = llmeval.Assess(config, candidate, baseline, &second, o.mode)
	}
	if historyIssue != "" {
		report.HistoryStatus = historyIssue
		if report.Verdict == "passed" {
			report.Verdict = "insufficient_data"
		}
	}
	if ctx.Err() != nil {
		report.Verdict = "execution_error"
	}
	report.PolicySHA = policySHA
	report.Reproduction = "loadtrace llm-eval --policy policy.json --cases cases.jsonl --target-id " + candidate.TargetID +
		" --model " + candidate.Model + " --revision " + candidate.Revision +
		" --corpus-sha256 " + candidate.CorpusHash + " --policy-sha256 " + policySHA + " --mode " + o.mode + " --out reproduced"
	if o.strict {
		report.Reproduction += " --strict-insufficient"
	}
	if o.allowRemote {
		report.Reproduction += " --allow-remote"
	}
	if baseline != nil {
		report.BaselineSHA = o.baselineSHA
		report.Reproduction += " --baseline baseline.json --baseline-sha256 " + o.baselineSHA + " --baseline-revision " + baseline.Revision
	}
	if err = writeLLMArtifacts(o.out, func(dir string) error { return llmeval.WriteReport(dir, report) }); err != nil {
		return 1, err
	}
	fmt.Println(report.Verdict)
	switch {
	case report.Verdict == "execution_error":
		return 1, nil
	case o.mode == "block" && report.Verdict == "regression":
		return 2, nil
	case o.strict && report.Verdict == "insufficient_data":
		return 3, nil
	default:
		return 0, nil
	}
}

func readLLMDocument(path string, value any, limit int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || int64(len(data)) > limit {
		return nil, errors.New("cannot read JSON document within bounds")
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if err = d.Decode(value); err != nil {
		return nil, err
	}
	if err = d.Decode(new(any)); err != io.EOF {
		return nil, errors.New("expected exactly one JSON document")
	}
	return data, nil
}

func loadLLMBaseline(o llmOptions, c llmeval.Config, cases []llmeval.Case) (*llmeval.Run, string) {
	if o.baseline == "" {
		return nil, ""
	}
	if !safeDigest.MatchString(o.baselineSHA) || o.baselineRevision == "" {
		return nil, "baseline_untrusted"
	}
	var b llmeval.Run
	raw, err := readLLMDocument(o.baseline, &b, 64<<20)
	if err != nil {
		return nil, "baseline_invalid"
	}
	if fmt.Sprintf("%x", sha256.Sum256(raw)) != o.baselineSHA || b.Revision != o.baselineRevision {
		return nil, "baseline_untrusted"
	}
	if llmeval.ValidateBaseline(c, b, cases, o.target) != nil {
		return nil, "baseline_incompatible"
	}
	return &b, ""
}

func writeLLMArtifacts(path string, write func(string) error) error {
	parent := filepath.Dir(path)
	if err := os.MkdirAll(parent, 0755); err != nil {
		return err
	}
	dir, err := os.MkdirTemp(parent, ".llm-eval-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	if err = write(dir); err != nil {
		return err
	}
	return os.Rename(dir, path)
}
