package lab

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
)

type Step struct {
	Method  string            `json:"method"`
	Path    string            `json:"path"`
	Query   map[string]string `json:"query,omitempty"`
	Headers map[string]string `json:"headers,omitempty"`
	Body    string            `json:"body,omitempty"`
	Capture map[string]string `json:"capture,omitempty"`
}

type Scenario struct {
	ID    string `json:"id"`
	Steps []Step `json:"steps"`
}

var variable = regexp.MustCompile(`\{\{([A-Za-z][A-Za-z0-9_]{0,39})\}\}`)
var variableName = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]{0,39}$`)
var headerName = regexp.MustCompile("^[a-zA-Z0-9!#$%&'*+.^_|`~-]+$")

func validateScenario(s *Scenario) error {
	if len(s.Steps) == 0 || len(s.Steps) > 24 {
		return errors.New("provide 1–24 steps")
	}
	for i, step := range s.Steps {
		if !slices.Contains([]string{"GET", "HEAD", "POST", "PUT", "PATCH", "DELETE", "OPTIONS"}, step.Method) {
			return fmt.Errorf("step %d: unsupported method", i+1)
		}
		if len(step.Path) > 512 || !strings.HasPrefix(step.Path, "/") || strings.HasPrefix(step.Path, "//") || strings.ContainsAny(step.Path, "\\?#\r\n") || len(step.Body) > 32768 {
			return fmt.Errorf("step %d: invalid path or body exceeds 32 KiB", i+1)
		}
		for key, value := range step.Headers {
			if !headerName.MatchString(key) || !allowedHeader(key) || strings.ContainsAny(value, "\r\n") || len(value) > 2048 {
				return fmt.Errorf("step %d: disallowed header %q", i+1, key)
			}
		}
		for key, selector := range step.Capture {
			if !variableName.MatchString(key) || len(selector) > 200 || selector == "" {
				return fmt.Errorf("step %d: invalid capture", i+1)
			}
		}
		for key, value := range step.Query {
			if sensitiveParameter(key) || len(key) > 256 || len(value) > 2048 {
				return fmt.Errorf("step %d: disallowed or oversized query field %q", i+1, key)
			}
		}
		if len(step.Headers) > 24 || len(step.Query) > 32 || len(step.Capture) > 8 {
			return fmt.Errorf("step %d: exceeded header, query or capture limit", i+1)
		}
	}
	s.ID = fingerprint(s.Steps)
	return nil
}

func allowedHeader(name string) bool {
	name = strings.ToLower(name)
	return name == "accept" || name == "content-type" || name == "if-match" || name == "if-none-match" || name == "accept-language"
}

func validOrigin(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Hostname() != "" && u.User == nil && u.Path == "" && u.RawQuery == "" && !u.ForceQuery && u.Fragment == ""
}

func fingerprint(v any) string {
	data, _ := json.Marshal(v)
	hash := sha256.Sum256(data)
	return hex.EncodeToString(hash[:])
}

type Request struct {
	Target   string   `json:"target"`
	Scenario string   `json:"scenario,omitempty"`
	Profile  string   `json:"profile"`
	Demo     string   `json:"demo,omitempty"`
	Revision string   `json:"revision,omitempty"`
	Seed     int      `json:"seed,omitempty"`
	Seconds  int      `json:"seconds"`
	Rate     int      `json:"rate"`
	MaxP99   float64  `json:"max_p99_ms,omitempty"`
	MaxError *float64 `json:"max_error_percent,omitempty"`
}

type Summary struct {
	Count        int     `json:"count"`
	Client       int     `json:"http_4xx"`
	Server       int     `json:"http_5xx"`
	Network      int     `json:"network"`
	Dropped      int     `json:"dropped"`
	P50          float64 `json:"p50"`
	P90          float64 `json:"p90"`
	P95          float64 `json:"p95"`
	P99          float64 `json:"p99"`
	RPS          float64 `json:"rps"`
	ErrorPercent float64 `json:"error_percent"`
}

type RequestSample struct {
	Operation string  `json:"operation"`
	Status    int     `json:"status"`
	Duration  float64 `json:"duration_ms"`
}

type Window struct {
	At time.Time `json:"at"`
	Summary
	Slowest []RequestSample `json:"slowest,omitempty"`
}

type Observation struct {
	ID                   string            `json:"id"`
	At                   time.Time         `json:"at"`
	PoolInUse            int               `json:"pool_in_use"`
	PoolLimit            int               `json:"pool_limit"`
	PeakQueue            int               `json:"peak_queue"`
	MaxWaitMS            float64           `json:"max_wait_ms"`
	SQLPerRequest        int               `json:"sql_per_request"`
	RetainedBytes        int               `json:"retained_bytes"`
	LagMS                float64           `json:"lag_ms"`
	BlockingMS           float64           `json:"synchronous_work_ms"`
	RSSBytes             uint64            `json:"rss_bytes"`
	ContainerMemoryBytes uint64            `json:"container_memory_bytes,omitempty"`
	CPUSeconds           float64           `json:"cpu_seconds"`
	RXBytes              uint64            `json:"rx_bytes"`
	TXBytes              uint64            `json:"tx_bytes"`
	LogEvents            map[string]uint64 `json:"log_events,omitempty"`
}

type Finding struct {
	Title       string   `json:"title"`
	Evidence    []string `json:"evidence"`
	Explanation string   `json:"explanation"`
	Alternative string   `json:"alternative"`
	Check       string   `json:"check"`
}

type Run struct {
	ID           string             `json:"id"`
	State        string             `json:"state"`
	Sequence     int                `json:"sequence"`
	Config       Request            `json:"config"`
	Engine       string             `json:"engine,omitempty"`
	Created      time.Time          `json:"created"`
	Started      *time.Time         `json:"started,omitempty"`
	Ended        *time.Time         `json:"ended,omitempty"`
	Error        string             `json:"error,omitempty"`
	SLA          string             `json:"sla"`
	Overall      Summary            `json:"overall"`
	Operations   map[string]Summary `json:"operations,omitempty"`
	Windows      []Window           `json:"windows"`
	Observations []Observation      `json:"observations"`
	Findings     []Finding          `json:"findings"`
	AIReview     string             `json:"ai_review,omitempty"`
}

func (r Run) Terminal() bool {
	return r.State != "queued" && r.State != "running"
}

type samples struct {
	durations []float64
	Summary
}

func (s *samples) add(ms float64, status string) {
	s.durations = append(s.durations, ms)
	switch {
	case status == "0" || status == "":
		s.Network++
	case strings.HasPrefix(status, "4"):
		s.Client++
	case strings.HasPrefix(status, "5"):
		s.Server++
	}
}

func (s *samples) summary(seconds float64) Summary {
	result := s.Summary
	result.Count = len(s.durations)
	if result.Count == 0 {
		return result
	}
	sorted := slices.Clone(s.durations)
	slices.Sort(sorted)
	percentile := func(p float64) float64 { return sorted[int(math.Ceil(p*float64(len(sorted))))-1] }
	result.P50, result.P90, result.P95, result.P99 = percentile(.5), percentile(.9), percentile(.95), percentile(.99)
	result.ErrorPercent = 100 * float64(s.Client+s.Server+s.Network) / float64(result.Count)
	if seconds > 0 {
		result.RPS = float64(result.Count) / seconds
	}
	return result
}
