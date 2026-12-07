package main

import (
	"fmt"
	"html/template"
	"os"
	"slices"
	"strings"

	"github.com/qa-automation-engineering/loadtrace-qa/internal/lab"
)

type evidenceRow struct {
	Operation, Metric, Rule, Limit, Baseline, Candidate, Change, Repeat, Requests, RPS string
	Confirmed                                                                          bool
}

type evidenceReport struct {
	Result lab.GateResult
	Checks []namedCheck
	Rows   []evidenceRow
	Replay string
}

type namedCheck struct {
	Name string
	lab.GateCheck
}

func reportView(r lab.GateResult, bundled bool) evidenceReport {
	view := evidenceReport{Result: r, Replay: "loadtrace gate --replay ./evidence"}
	if !bundled {
		view.Replay += " --workload ./path/to/original-workload.json"
	}
	view.Replay += " --output ./replay"
	for _, name := range []string{"history", "budget"} {
		if check, exists := r.Controls[name]; exists {
			view.Checks = append(view.Checks, namedCheck{name, check})
		}
	}
	findings := slices.Clone(r.Findings)
	slices.SortStableFunc(findings, func(a, b lab.GateFinding) int {
		switch {
		case a.Confirmed && !b.Confirmed:
			return -1
		case b.Confirmed && !a.Confirmed:
			return 1
		default:
			return 0
		}
	})
	for _, f := range findings {
		row := evidenceRow{Operation: f.Operation, Metric: f.Metric, Rule: f.Rule, Limit: "—", Baseline: "—", Repeat: "—",
			Candidate: fmt.Sprintf("%.3f", f.Candidate), Requests: fmt.Sprint(f.Samples),
			RPS: fmt.Sprintf("%.2f", r.Candidate.Operations[f.Operation].RPS), Confirmed: f.Confirmed}
		reference := f.Baseline
		for _, baseline := range r.Baseline {
			if _, ok := baseline.Operations[f.Operation]; ok {
				var series []float64
				for _, item := range r.Baseline {
					if m, ok := item.Operations[f.Operation]; ok {
						switch f.Metric {
						case "p95_ms":
							series = append(series, m.P95)
						case "p99_ms":
							series = append(series, m.P99)
						case "error_percent":
							series = append(series, m.ErrorPercent)
						}
					}
				}
				if len(series) > 0 {
					slices.Sort(series)
					row.Baseline = fmt.Sprintf("%.3f", (series[(len(series)-1)/2]+series[len(series)/2])/2)
				}
				break
			}
		}
		budget := r.Budgets[f.Operation]
		limit := f.Limit
		if limit == nil {
			switch f.Metric {
			case "p95_ms":
				limit = budget.P95MS
			case "p99_ms":
				limit = budget.P99MS
			case "error_percent":
				limit = budget.ErrorPercent
			}
		}
		if limit != nil {
			row.Limit = fmt.Sprintf("%.3f", *limit)
		}
		if f.Limit != nil {
			reference = *f.Limit
		}
		row.Change = fmt.Sprintf("%+.3f", f.Candidate-reference)
		if f.Repeat != nil {
			row.Repeat = fmt.Sprintf("%.3f", *f.Repeat)
		}
		view.Rows = append(view.Rows, row)
	}
	return view
}

func budgetMarkdown(r lab.GateResult, bundled bool) string {
	view := reportView(r, bundled)
	var out strings.Builder
	fmt.Fprintf(&out, "## LoadTrace QA · %s\n\n%s\n\n", r.Status, r.Reason)
	for _, c := range view.Checks {
		fmt.Fprintf(&out, "- **%s** · %s (%s). %s.\n", c.Name, c.Status, c.Policy, c.Reason)
		for _, gap := range c.Gaps {
			fmt.Fprintf(&out, "  - `%s` · %s · %s\n", gap.Operation, gap.Metric, gap.Reason)
		}
	}
	fmt.Fprintf(&out, "\nComparable historical runs: **%d**.\n\n", len(r.Baseline))
	if len(view.Rows) != 0 {
		out.WriteString("| Operation | Metric | Rule | Budget | Historical median | Candidate | Change vs rule | Repeat | Requests | req/s | Confirmed |\n|---|---|---|---:|---:|---:|---:|---:|---:|---:|---|\n")
		for _, row := range view.Rows {
			fmt.Fprintf(&out, "| `%s` | %s | %s | %s | %s | %s | %s | %s | %s | %s | %t |\n",
				row.Operation, row.Metric, row.Rule, row.Limit, row.Baseline, row.Candidate, row.Change,
				row.Repeat, row.Requests, row.RPS, row.Confirmed)
		}
	}
	fmt.Fprintf(&out, "\np95 is the time within which 95%% of requests finish. Download the evidence and start the same test services to replay.\n\n```sh\n%s\n```\n", view.Replay)
	return out.String()
}

var evidenceHTML = template.Must(template.New("evidence").Parse(`<!doctype html>
<html lang="en"><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<title>LoadTrace QA evidence</title><style>
body{font:16px/1.5 system-ui,sans-serif;margin:0;color:#242337;background:#faf9ff}
main{max-width:1120px;margin:auto;padding:2rem clamp(1rem,4vw,3rem)}header{border-radius:1rem;background:#ede5ff;padding:1.5rem}
header.passed{background:#d9f6e8}h1{margin:.25rem 0}section{margin:1.5rem 0}
.table{overflow:auto}table{width:100%;border-collapse:collapse;background:#fff}th,td{text-align:left;padding:.6rem;border-bottom:1px solid #dcd7ec}
code,pre{background:#efebf8;border-radius:.35rem}pre{padding:1rem;overflow:auto}
</style><main><header class="{{.Result.Status}}"><small>LoadTrace QA</small><h1>{{.Result.Status}}</h1>
<p>{{.Result.Reason}}</p></header>
<section><h2>Controls</h2><ul>{{range .Checks}}<li><strong>{{.Name}}</strong> · {{.Status}} ({{.Policy}}). {{.Reason}}
{{if .Gaps}}<ul>{{range .Gaps}}<li><code>{{.Operation}}</code> · {{.Metric}} · {{.Reason}}</li>{{end}}</ul>{{end}}</li>{{end}}</ul>
<p>Comparable historical runs: {{len .Result.Baseline}}.</p>
{{if .Result.RejectedHistory}}<ul>{{range $name,$count := .Result.RejectedHistory}}<li>{{$name}} · {{$count}}</li>{{end}}</ul>{{end}}</section>
{{if .Rows}}<section><h2>Findings</h2><div class="table" tabindex="0"><table><thead><tr>
<th>Operation</th><th>Metric</th><th>Rule</th><th>Budget</th><th>Historical median</th><th>Candidate</th><th>Change vs rule</th><th>Repeat</th><th>Requests</th><th>req/s</th><th>Confirmed</th></tr></thead>
<tbody>{{range .Rows}}<tr><td><code>{{.Operation}}</code></td><td>{{.Metric}}</td><td>{{.Rule}}</td><td>{{.Limit}}</td><td>{{.Baseline}}</td><td>{{.Candidate}}</td><td>{{.Change}}</td><td>{{.Repeat}}</td><td>{{.Requests}}</td><td>{{.RPS}}</td><td>{{if .Confirmed}}Yes{{else}}No{{end}}</td></tr>{{end}}</tbody></table></div></section>{{end}}
<section><h2>Replay</h2><pre>{{.Replay}}</pre><p>p95 is the time within which 95% of requests finish.</p></section>
</main></html>`))

func writeGateHTML(path string, r lab.GateResult, bundled bool) error {
	if r.Schema != 2 {
		return nil
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	if err := evidenceHTML.Execute(f, reportView(r, bundled)); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}
