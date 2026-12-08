package llmeval

import (
	"bytes"
	"encoding/json"
	"fmt"
	"html/template"
	"os"
	"path/filepath"
)

func WriteReport(dir string, report Report) error {
	for _, item := range []struct {
		name string
		run  *Run
	}{{"candidate.json", &report.Candidate}, {"baseline.json", report.Baseline}, {"confirmation.json", report.Confirmation}} {
		if item.run != nil {
			if err := writeJSON(dir, item.name, item.run); err != nil {
				return err
			}
		}
	}
	if err := writeJSON(dir, "llm-report.json", report); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, "summary.md"), []byte(Markdown(report)), 0600); err != nil {
		return err
	}
	var html bytes.Buffer
	if err := reportTemplate.Execute(&html, report); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "report.html"), html.Bytes(), 0600)
}

func writeJSON(dir, file string, v any) error {
	raw, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, file), append(raw, '\n'), 0600)
}

func difference(now, before *float64) string {
	if now == nil || before == nil {
		return "—"
	}
	return fmt.Sprintf("%+.2f", *now-*before)
}

var reportTemplate = template.Must(template.New("llm-evaluation").Funcs(template.FuncMap{
	"value":   display,
	"delta":   difference,
	"checked": func(s Stats) int { return s.Correct + s.Incorrect },
	"unique": func(r Run) int {
		ids := map[string]bool{}
		for _, attempt := range r.Attempts {
			ids[attempt.CaseID] = true
		}
		return len(ids)
	},
	"rate": func(r Run) string {
		if r.WindowMS <= 0 {
			return "—"
		}
		return fmt.Sprintf("%.2f", float64(r.Admitted)*1000/r.WindowMS)
	},
}).Parse(`<!doctype html>
<html lang="en"><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<title>LLM Evaluation · LoadTrace QA</title>
<style>
*{box-sizing:border-box}body{margin:0;background:#f7f6fb;color:#202134;font:15px/1.5 system-ui,sans-serif}
main{width:min(1220px,96%);margin:2rem auto}header,section{background:white;border:1px solid #dedcec;border-radius:12px;padding:1.15rem;margin-bottom:1rem}
header{background:#eeebfa}h1,h2,p{margin:0 0 .45rem}h2{font-size:1.16rem}p:last-child{margin-bottom:0}
.scroll{overflow-x:auto}table{width:100%;border-collapse:collapse;font-variant-numeric:tabular-nums}th,td{text-align:left;padding:.45rem .6rem;border-bottom:1px solid #ebe8f1;white-space:nowrap}thead{background:#f7f5fc}
.badge{display:inline-block;background:#dfefe9;color:#134c3a;padding:.15rem .65rem;border-radius:20px;font-weight:700}
.badge[data-verdict=regression],.badge[data-verdict=execution_error]{background:#fae3e7;color:#782b3d}
.badge[data-verdict=insufficient_data]{background:#fff1d2;color:#684300}code{overflow-wrap:anywhere}pre{white-space:pre-wrap;overflow-wrap:anywhere;background:#f7f5fc;padding:.6rem}meter{width:9rem}
</style>
<main><header><h1>LoadTrace QA · LLM evaluation</h1>
<p><span class="badge" data-verdict="{{.Verdict}}">{{.Verdict}}</span> · {{.Mode}} · baseline {{.HistoryStatus}}</p>
<p>{{.Candidate.Model}} · {{.Candidate.Revision}} · {{unique .Candidate}} unique cases · {{.Configuration.RepeatPerCase}} attempts per case</p></header>
<section><h2>Measurements</h2><div class="scroll"><table>
<thead><tr><th>Run</th><th>Correct / planned</th><th>Correct / checked</th><th>Request / evaluation errors</th><th>Skipped</th><th>p50 / p95 full (ms)</th><th>p50 / p95 first text (ms)</th><th>Mean tokens</th><th>Usage / planned</th></tr></thead><tbody>
{{with .BaselineStats}}<tr><th>Baseline</th>{{template "stats" .}}</tr>{{end}}
<tr><th>Candidate</th>{{template "stats" .CandidateStats}}</tr>
{{with .ConfirmationStats}}<tr><th>Confirmation</th>{{template "stats" .}}</tr>{{end}}
</tbody></table></div>
{{if .BaselineStats}}<p>Candidate minus baseline, descriptive: p95 full {{delta .CandidateStats.P95FullMS .BaselineStats.P95FullMS}} ms · p95 first text {{delta .CandidateStats.P95TTFTMS .BaselineStats.P95TTFTMS}} ms · mean tokens {{delta .CandidateStats.MeanTokens .BaselineStats.MeanTokens}}. Relative budgets use matched attempts.</p>{{end}}
<p>Candidate admissions: {{.Candidate.Admitted}} at {{rate .Candidate}} req/s · planned {{.Candidate.PlannedRate}} req/s · concurrency {{.Configuration.Concurrency}}.</p>
{{with .CandidateStats}}<p>Token usage measured: {{.InputTokens}} input and {{.OutputTokens}} output. First text sample size: {{.TTFTRunCount}}.</p>{{end}}
{{if .Pricing}}<p>Price card {{.Pricing.Version}}, {{.Pricing.Currency}} per million tokens: {{.Pricing.InputPerMillion}} input and {{.Pricing.OutputPerMillion}} output. Candidate estimated cost: {{value .CandidateStats.EstimatedTotal}} {{.Pricing.Currency}}.</p>{{end}}
</section>
<section><h2>Quality by category</h2><div class="scroll"><table><thead><tr><th>Category</th><th>Baseline correct / planned</th><th>Candidate correct / planned</th><th>Candidate share</th><th>New failing cases</th></tr></thead><tbody>
{{range $label,$g := .Categories}}<tr><th>{{$label}}</th><td>{{with $g.Baseline}}{{.Correct}}/{{.Planned}}{{else}}—{{end}}</td>
<td>{{$g.Candidate.Correct}}/{{$g.Candidate.Planned}}</td><td><meter min="0" max="100" value="{{$g.Candidate.AccuracyAllPct}}">{{$g.Candidate.AccuracyAllPct}}%</meter></td>
<td>{{range $g.NewFailingCases}}<code>{{.}}</code> {{else}}—{{end}}</td></tr>{{end}}</tbody></table></div></section>
<section><h2>Gate decisions</h2><p>Candidate · {{.Initial.Verdict}}</p>{{template "decision" .Initial}}
{{with .Repeat}}<p>Confirmation · {{.Verdict}}</p>{{template "decision" .}}{{end}}</section>
<section><h2>Reproduction</h2><p>Corpus <code>{{.Candidate.CorpusHash}}</code></p><p>Policy <code>{{.PolicySHA}}</code></p>
<p>Conditions <code>{{.Candidate.Fingerprint}}</code></p>
<p>Set the approved endpoint in <code>LOADTRACE_LLM_URL</code>. Use the original corpus and policy. Private payloads are omitted from this report.</p>
<pre>{{.Reproduction}}</pre>
</section>
</main></html>
{{define "stats"}}<td>{{.Correct}}/{{.Planned}}</td><td>{{.Correct}}/{{checked .}}</td><td>{{.RequestErrors}} / {{.EvaluationErrors}}</td><td>{{.NotRun}}</td><td>{{value .P50FullMS}} / {{value .P95FullMS}}</td><td>{{value .P50TTFTMS}} / {{value .P95TTFTMS}}</td><td>{{value .MeanTokens}}</td><td>{{.UsageCount}}/{{.Planned}}</td>{{end}}
{{define "decision"}}{{if or .Missing .Findings}}<ul>{{range .Missing}}<li>Insufficient data for <code>{{.}}</code></li>{{end}}
{{range .Findings}}<li>{{if .CaseID}}Case <code>{{.CaseID}}</code>, rule <code>{{.RuleID}}</code>{{else}}<code>{{.Code}}</code> {{.Category}} measured {{value .Actual}}, limit {{value .Limit}}{{end}}</li>{{end}}</ul>{{end}}{{end}}`))
