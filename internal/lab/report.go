package lab

import (
	"bytes"
	"errors"
	"fmt"
	"html/template"
	"sort"
	"strings"

	"github.com/go-pdf/fpdf"
	"golang.org/x/image/font/gofont/gobold"
	"golang.org/x/image/font/gofont/goregular"
)

type Comparison struct {
	Baseline          string   `json:"baseline"`
	Candidate         string   `json:"candidate"`
	BaselineRevision  string   `json:"baseline_revision"`
	CandidateRevision string   `json:"candidate_revision"`
	Comparable        bool     `json:"comparable"`
	Reason            string   `json:"reason,omitempty"`
	DeltaMS           float64  `json:"p99_delta_ms"`
	DeltaPercent      *float64 `json:"p99_delta_percent"`
}

func Compare(base, next Run) Comparison {
	out := Comparison{Baseline: base.ID, Candidate: next.ID, BaselineRevision: base.Config.Revision, CandidateRevision: next.Config.Revision}
	a, b := base.Config, next.Config
	sameShape := a.Scenario == b.Scenario && a.Demo == b.Demo
	if a.Demo != "" && b.Demo != "" && strings.TrimSuffix(a.Demo, "-fixed") == strings.TrimSuffix(b.Demo, "-fixed") {
		sameShape = true
	}
	if base.State != "completed" || next.State != "completed" || base.Engine != next.Engine || !sameShape ||
		a.Target != b.Target || a.Profile != b.Profile || a.Rate != b.Rate || a.Seconds != b.Seconds || a.Seed != b.Seed {
		out.Reason = "Completed runs need matching target, workload, profile, seed and engine."
		return out
	}
	out.Comparable = true
	out.DeltaMS = next.Overall.P99 - base.Overall.P99
	if base.Overall.P99 > 0 {
		p := 100 * out.DeltaMS / base.Overall.P99
		out.DeltaPercent = &p
	}
	return out
}

type section struct {
	Title string
	Lines []string
}

func reportSections(run Run, comparison *Comparison) []section {
	m := run.Overall
	revision := run.Config.Revision
	if revision == "" {
		revision = "unspecified"
	}
	sections := []section{
		{Title: "Run", Lines: []string{
			"ID: " + run.ID + " | State: " + run.State + " | SLA: " + run.SLA,
			"Queued (UTC): " + run.Created.Format("2006-01-02 15:04:05"),
			"Target: " + run.Config.Target + " | Demo: " + run.Config.Demo + " | Revision: " + revision,
			fmt.Sprintf("Profile: %s | Peak: %d iterations/s | Scheduled: %ds | Seed: %d", run.Config.Profile, run.Config.Rate, run.Config.Seconds, run.Config.Seed),
			"Scenario: " + run.Config.Scenario,
			"Engine: " + run.Engine,
		}},
		{Title: "Measured HTTP results", Lines: []string{
			fmt.Sprintf("Sample: %d completed HTTP requests | Throughput: %.2f req/s | Dropped iterations: %d", m.Count, m.RPS, m.Dropped),
			fmt.Sprintf("p50 %.2f ms | p90 %.2f ms | p95 %.2f ms | p99 %.2f ms", m.P50, m.P90, m.P95, m.P99),
			fmt.Sprintf("Errors %.2f%% | HTTP 4xx: %d | HTTP 5xx: %d | Network: %d", m.ErrorPercent, m.Client, m.Server, m.Network),
			"Percentiles use nearest rank over measured HTTP durations. Throughput divides completions by elapsed runner time.",
		}},
	}
	if run.Started != nil && run.Ended != nil {
		sections[0].Lines = append(sections[0].Lines, fmt.Sprintf("Wall time: %.2fs", run.Ended.Sub(*run.Started).Seconds()))
	}
	if run.Config.MaxP99 > 0 {
		sections[0].Lines = append(sections[0].Lines, fmt.Sprintf("p99 threshold: %.2f ms", run.Config.MaxP99))
	}
	if run.Config.MaxError != nil {
		sections[0].Lines = append(sections[0].Lines, fmt.Sprintf("Error threshold: %.2f%%", *run.Config.MaxError))
	}
	if run.Error != "" {
		sections[0].Lines = append(sections[0].Lines, run.Error)
	}
	operations := section{Title: "Per-operation results"}
	names := make([]string, 0, len(run.Operations))
	for name := range run.Operations {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		m := run.Operations[name]
		operations.Lines = append(operations.Lines, fmt.Sprintf("%s | %d requests | p99 %.2f ms | errors %.2f%%", name, m.Count, m.P99, m.ErrorPercent))
	}
	sections = append(sections, operations)
	for _, f := range run.Findings {
		lines := []string{f.Explanation, "Evidence: " + strings.Join(f.Evidence, ", "), "Alternative: " + f.Alternative, "Verify: " + f.Check}
		sections = append(sections, section{Title: f.Title, Lines: lines})
	}
	observations := section{Title: "Target telemetry"}
	for _, o := range run.Observations {
		observations.Lines = append(observations.Lines, fmt.Sprintf("%s %s | pool %d/%d | peak queue %d | max wait %.2f ms | SQL/request %d | retained %d B | event loop %.2f ms",
			o.ID, o.At.UTC().Format("15:04:05.000"), o.PoolInUse, o.PoolLimit, o.PeakQueue, o.MaxWaitMS, o.SQLPerRequest, o.RetainedBytes, o.LagMS))
		observations.Lines = append(observations.Lines, fmt.Sprintf("CPU %.2f s | process RSS %d B | container memory %d B | network RX %d B / TX %d B", o.CPUSeconds, o.RSSBytes, o.ContainerMemoryBytes, o.RXBytes, o.TXBytes))
		for _, event := range []string{"pool_queue_full", "slow_query", "connection_timeout"} {
			if count := o.LogEvents[event]; count > 0 {
				observations.Lines = append(observations.Lines, fmt.Sprintf("%s: %d log events in the trailing collection period", event, count))
			}
		}
	}
	if len(observations.Lines) == 0 {
		observations.Lines = []string{"Target telemetry unavailable."}
	}
	sections = append(sections, observations)
	if comparison != nil {
		lines := []string{"Baseline: " + comparison.Baseline + " (" + comparison.BaselineRevision + ")", "Candidate: " + comparison.Candidate + " (" + comparison.CandidateRevision + ")"}
		if comparison.Comparable {
			lines = append(lines, fmt.Sprintf("p99 change: %+.2f ms", comparison.DeltaMS))
			if comparison.DeltaPercent != nil {
				lines = append(lines, fmt.Sprintf("Relative p99 change: %+.2f%%", *comparison.DeltaPercent))
			}
		} else {
			lines = append(lines, comparison.Reason)
		}
		sections = append(sections, section{Title: "Baseline comparison", Lines: lines})
	}
	if run.AIReview != "" {
		sections = append(sections, section{Title: "AI review (hypothesis)", Lines: []string{run.AIReview}})
	}
	return sections
}

var reportHTML = template.Must(template.New("report").Parse(`<!doctype html>
<html lang="en"><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>LoadTrace QA run report</title><style>
body{background:#eaf2ef;color:#142c28;font:16px/1.6 system-ui;margin:0}main{max-width:920px;margin:auto;padding:36px 20px}
header{background:#183f37;border-radius:20px;padding:24px;color:#edfff8}h1{margin:0}section{margin-top:16px;border:1px solid #b7d4cb;border-radius:14px;background:white;padding:12px 20px;overflow-wrap:anywhere}
li{margin:4px 0}@media print{body{background:white}section{break-inside:avoid}header{color:#142c28;background:white}}
</style><main><header><h1>LoadTrace QA</h1><p>Performance run report</p></header>
{{range .}}<section><h2>{{.Title}}</h2><ul>{{range .Lines}}<li>{{.}}</li>{{end}}</ul></section>{{end}}
</main></html>`))

func Report(run Run, base *Run, format string) ([]byte, string, error) {
	var comparison *Comparison
	if base != nil {
		result := Compare(*base, run)
		comparison = &result
	}
	sections := reportSections(run, comparison)
	var buffer bytes.Buffer
	switch format {
	case "html":
		err := reportHTML.Execute(&buffer, sections)
		return buffer.Bytes(), "text/html; charset=utf-8", err
	case "md":
		buffer.WriteString("# LoadTrace QA run report\n")
		escape := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", "[", "\\[", "]", "\\]", "\n", " ")
		for _, s := range sections {
			fmt.Fprintf(&buffer, "\n## %s\n\n", escape.Replace(s.Title))
			for _, line := range s.Lines {
				fmt.Fprintf(&buffer, "- %s\n", escape.Replace(line))
			}
		}
		return buffer.Bytes(), "text/markdown; charset=utf-8", nil
	case "pdf":
		pdf := fpdf.New("P", "mm", "A4", "")
		pdf.AddUTF8FontFromBytes("Go", "", goregular.TTF)
		pdf.AddUTF8FontFromBytes("Go", "B", gobold.TTF)
		pdf.SetMargins(16, 16, 16)
		pdf.SetAutoPageBreak(true, 16)
		pdf.SetFooterFunc(func() {
			pdf.SetY(-12)
			pdf.SetFont("Go", "", 9)
			pdf.CellFormat(0, 5, fmt.Sprint(pdf.PageNo()), "", 0, "R", false, 0, "")
		})
		pdf.AddPage()
		pdf.SetFont("Go", "B", 23)
		pdf.SetTextColor(24, 63, 55)
		pdf.CellFormat(0, 14, "LoadTrace QA run report", "", 1, "L", false, 0, "")
		for _, s := range sections {
			if pdf.GetY() > 254 {
				pdf.AddPage()
			}
			pdf.SetFont("Go", "B", 14)
			pdf.Ln(4)
			pdf.CellFormat(0, 8, s.Title, "", 1, "L", false, 0, "")
			pdf.SetFont("Go", "", 10)
			for _, line := range s.Lines {
				pdf.MultiCell(0, 5, line, "", "L", false)
			}
		}
		err := pdf.Output(&buffer)
		return buffer.Bytes(), "application/pdf", err
	default:
		return nil, "", errors.New("report format must be html, md or pdf")
	}
}
