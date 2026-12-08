package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/qa-automation-engineering/loadtrace-qa/internal/lab"
)

func main() {
	code, err := command(os.Args[1:])
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
	}
	os.Exit(code)
}

func env(key, fallback string) string {
	if s := os.Getenv(key); s != "" {
		return s
	}
	return fallback
}

func serve() error {
	targets := map[string]lab.Target{"demo": {Origin: env("LOADTRACE_DEMO", "http://127.0.0.1:8081")}}
	if raw := os.Getenv("LOADTRACE_TARGETS"); raw != "" {
		if err := json.Unmarshal([]byte(raw), &targets); err != nil {
			return errors.New("invalid LOADTRACE_TARGETS configuration")
		}
	}
	store, err := lab.Open(env("LOADTRACE_DB", "loadtrace.sqlite"))
	if err != nil {
		return err
	}
	defer store.Close()
	engine, err := lab.NewEngine(store, targets, env("LOADTRACE_K6", "k6"))
	if err != nil {
		return err
	}
	defer engine.Close()
	server := &http.Server{
		Addr:              env("LOADTRACE_BIND", "127.0.0.1:8080"),
		Handler:           lab.Handler(engine, os.DirFS(env("LOADTRACE_WEB", "web/dist"))),
		ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 12 * time.Second, WriteTimeout: 35 * time.Second, IdleTimeout: 60 * time.Second,
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	stopped := make(chan error, 1)
	go func() { stopped <- server.ListenAndServe() }()
	log.Printf("LoadTrace QA listening at %s", server.Addr)
	select {
	case err := <-stopped:
		return err
	case <-ctx.Done():
		shutdown, stop := context.WithTimeout(context.Background(), 5*time.Second)
		defer stop()
		return server.Shutdown(shutdown)
	}
}

func command(args []string) (int, error) {
	if len(args) == 0 || args[0] == "help" {
		fmt.Println("loadtrace serve | import FILE | run [flags] | gate [flags] | llm-eval [flags] | status ID | cancel ID | compare ID BASELINE | export ID FORMAT")
		return 0, nil
	}
	if args[0] == "serve" {
		err := serve()
		if err != nil {
			return 1, err
		}
		return 0, nil
	}
	if args[0] == "run" {
		return runCommand(args[1:])
	}
	if args[0] == "llm-eval" {
		return llmEvalCommand(args[1:])
	}
	if args[0] == "gate" {
		return gateCommand(args[1:])
	}
	suffix, err := resource(args)
	if err != nil {
		return 1, err
	}
	var body []byte
	method, media := http.MethodGet, "application/json"
	switch args[0] {
	case "import":
		file, err := os.Open(args[1])
		if err != nil {
			return 1, err
		}
		defer file.Close()
		body, err = io.ReadAll(io.LimitReader(file, (1<<20)+1))
		if err != nil {
			return 1, err
		}
		if len(body) > 1<<20 {
			return 1, errors.New("input exceeds 1 MiB")
		}
		method, media = http.MethodPost, "application/yaml"
	case "cancel":
		method, body = http.MethodPost, []byte("{}")
	}
	result, err := call(method, suffix, media, body)
	if err != nil {
		return 1, err
	}
	_, err = os.Stdout.Write(result)
	if err != nil {
		return 1, err
	}
	return 0, nil
}

func resource(args []string) (string, error) {
	switch {
	case args[0] == "import" && len(args) == 2:
		return "/import", nil
	case args[0] == "status" && len(args) == 2:
		return "/runs/" + url.PathEscape(args[1]), nil
	case args[0] == "cancel" && len(args) == 2:
		return "/runs/" + url.PathEscape(args[1]) + "/cancel", nil
	case args[0] == "compare" && len(args) == 3:
		return "/runs/" + url.PathEscape(args[1]) + "/compare?baseline=" + url.QueryEscape(args[2]), nil
	case args[0] == "export" && len(args) == 3:
		return "/runs/" + url.PathEscape(args[1]) + "/report/" + url.PathEscape(args[2]), nil
	default:
		return "", errors.New("invalid subcommand or arguments; see loadtrace help")
	}
}

func runCommand(args []string) (int, error) {
	flags := flag.NewFlagSet("run", flag.ContinueOnError)
	var req lab.Request
	var jsonOutput bool
	var maxError float64
	flags.StringVar(&req.Target, "target", "demo", "configured target")
	flags.StringVar(&req.Scenario, "scenario", "", "imported scenario ID")
	flags.StringVar(&req.Demo, "demo", "", "built-in case, for example pool")
	flags.StringVar(&req.Profile, "profile", "ramp", "ramp, spike or stress")
	flags.StringVar(&req.Revision, "revision", "", "target source revision")
	flags.IntVar(&req.Seed, "seed", 1, "scenario seed")
	flags.IntVar(&req.Rate, "rate", 35, "peak iterations per second")
	flags.IntVar(&req.Seconds, "seconds", 9, "scheduled seconds")
	flags.Float64Var(&req.MaxP99, "max-p99", 0, "maximum p99 in milliseconds")
	flags.Float64Var(&maxError, "max-errors", -1, "maximum error percentage")
	flags.BoolVar(&jsonOutput, "json", false, "machine-readable result")
	if err := flags.Parse(args); err != nil {
		return 1, err
	}
	if flags.NArg() != 0 {
		return 1, errors.New("unexpected positional argument")
	}
	if maxError >= 0 {
		req.MaxError = &maxError
	}
	if req.Scenario == "" && req.Demo == "" && req.Target == "demo" {
		req.Demo = "pool"
	}
	body, err := json.Marshal(req)
	if err != nil {
		return 1, err
	}
	result, err := call(http.MethodPost, "/runs", "application/json", body)
	if err != nil {
		return 1, err
	}
	var run lab.Run
	if err = json.Unmarshal(result, &run); err != nil {
		return 1, err
	}
	timeout := time.Now().Add(25 * time.Minute)
	for !run.Terminal() && time.Now().Before(timeout) {
		time.Sleep(500 * time.Millisecond)
		result, err = call(http.MethodGet, "/runs/"+run.ID, "", nil)
		if err != nil {
			return 1, err
		}
		if err = json.Unmarshal(result, &run); err != nil {
			return 1, err
		}
	}
	if jsonOutput {
		fmt.Println(string(result))
	} else {
		fmt.Printf("%s %s | requests %d | p99 %.2f ms | errors %.2f%% | SLA %s\n", run.ID, run.State, run.Overall.Count, run.Overall.P99, run.Overall.ErrorPercent, run.SLA)
	}
	if run.State != "completed" {
		return 1, fmt.Errorf("run did not complete: %s %s", run.State, run.Error)
	}
	if run.SLA == "fail" {
		return 2, nil
	}
	return 0, nil
}

func call(method, path, media string, body []byte) ([]byte, error) {
	client := http.Client{Timeout: 10 * time.Second}
	base := strings.TrimRight(env("LOADTRACE_URL", "http://127.0.0.1:8080"), "/")
	request, err := http.NewRequest(method, base+"/api/v1"+path, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	if media != "" {
		request.Header.Set("Content-Type", media)
	}
	response, err := client.Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	data, err := io.ReadAll(io.LimitReader(response.Body, 32<<20))
	if err != nil {
		return nil, err
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return nil, fmt.Errorf("%s: %s", response.Status, strings.TrimSpace(string(data)))
	}
	return data, nil
}
