package llmeval

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

const maxBody = 1 << 20

var identifier = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,79}$`)

type Case struct {
	ID           string `json:"id"`
	Category     string `json:"category"`
	Input        string `json:"input"`
	OutputFormat string `json:"output_format"`
	Checks       []Rule `json:"checks"`
}

type Rule struct {
	ID        string            `json:"id"`
	Kind      string            `json:"kind"`
	Path      string            `json:"path,omitempty"`
	Expected  json.RawMessage   `json:"expected,omitempty"`
	Options   []json.RawMessage `json:"options,omitempty"`
	Schema    json.RawMessage   `json:"schema,omitempty"`
	Min       *json.Number      `json:"min,omitempty"`
	Max       *json.Number      `json:"max,omitempty"`
	Exclusive bool              `json:"exclusive,omitempty"`
	Trim      bool              `json:"trim_space,omitempty"`
	Critical  bool              `json:"critical,omitempty"`
}

type Failure struct {
	Rule     string `json:"rule"`
	Path     string `json:"path,omitempty"`
	Reason   string `json:"reason"`
	Critical bool   `json:"critical,omitempty"`
}

func strictValue(raw []byte) (any, error) {
	if len(raw) > maxBody || !utf8.Valid(raw) {
		return nil, errors.New("invalid or oversized JSON")
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	value, err := readValue(d, 0)
	if err != nil {
		return nil, err
	}
	if _, err := d.Token(); err != io.EOF {
		return nil, errors.New("expected exactly one JSON value")
	}
	return value, nil
}

func readValue(d *json.Decoder, depth int) (any, error) {
	if depth > 64 {
		return nil, errors.New("JSON depth exceeds 64")
	}
	t, err := d.Token()
	if err != nil {
		return nil, err
	}
	switch t {
	case json.Delim('{'):
		result := map[string]any{}
		for d.More() {
			key, err := d.Token()
			if err != nil {
				return nil, err
			}
			name, ok := key.(string)
			if !ok {
				return nil, errors.New("invalid object member")
			}
			if _, duplicate := result[name]; duplicate {
				return nil, errors.New("duplicate object member")
			}
			result[name], err = readValue(d, depth+1)
			if err != nil {
				return nil, err
			}
		}
		_, err = d.Token()
		return result, err
	case json.Delim('['):
		result := []any{}
		for d.More() {
			item, err := readValue(d, depth+1)
			if err != nil {
				return nil, err
			}
			result = append(result, item)
		}
		_, err = d.Token()
		return result, err
	case json.Delim('}'), json.Delim(']'):
		return nil, errors.New("unexpected closing delimiter")
	}
	if n, ok := t.(json.Number); ok {
		if _, ok := exactNumber(n); !ok {
			return nil, errors.New("numeric representation exceeds bounds")
		}
	}
	return t, nil
}

func exactNumber(value any) (*big.Rat, bool) {
	n, ok := value.(json.Number)
	if !ok || len(n) > 160 {
		return nil, false
	}
	if i := strings.IndexAny(string(n), "Ee"); i >= 0 {
		exponent, err := strconv.Atoi(string(n)[i+1:])
		if err != nil || exponent < -1024 || exponent > 1024 {
			return nil, false
		}
	}
	return new(big.Rat).SetString(string(n))
}

func equal(a, b any) bool {
	switch x := a.(type) {
	case json.Number:
		left, _ := exactNumber(x)
		right, ok := exactNumber(b)
		return ok && left.Cmp(right) == 0
	case map[string]any:
		y, ok := b.(map[string]any)
		if !ok || len(x) != len(y) {
			return false
		}
		for k, v := range x {
			if w, exists := y[k]; !exists || !equal(v, w) {
				return false
			}
		}
		return true
	case []any:
		y, ok := b.([]any)
		if !ok || len(x) != len(y) {
			return false
		}
		for i := range x {
			if !equal(x[i], y[i]) {
				return false
			}
		}
		return true
	default:
		switch b.(type) {
		case nil, string, bool:
			return a == b
		}
		return false
	}
}

func validPointer(path string) bool {
	if len(path) > 512 || (path != "" && path[0] != '/') {
		return false
	}
	for i := 0; i < len(path); i++ {
		if path[i] == '~' && (i+1 == len(path) || (path[i+1] != '0' && path[i+1] != '1')) {
			return false
		}
	}
	return true
}

func atPath(value any, path string) (any, bool) {
	if path == "" {
		return value, true
	}
	for _, part := range strings.Split(path[1:], "/") {
		key := strings.ReplaceAll(strings.ReplaceAll(part, "~1", "/"), "~0", "~")
		switch x := value.(type) {
		case map[string]any:
			var ok bool
			if value, ok = x[key]; !ok {
				return nil, false
			}
		case []any:
			i, err := strconv.Atoi(key)
			if err != nil || i < 0 || i >= len(x) || strconv.Itoa(i) != key {
				return nil, false
			}
			value = x[i]
		default:
			return nil, false
		}
	}
	return value, true
}

func LoadCases(r io.Reader) ([]Case, error) {
	lr := &io.LimitedReader{R: r, N: (4 << 20) + 1}
	scan := bufio.NewScanner(lr)
	scan.Buffer(make([]byte, 4096), 128<<10)
	seen := map[string]bool{}
	var cases []Case
	for line := 1; scan.Scan(); line++ {
		raw := bytes.TrimSpace(scan.Bytes())
		if len(raw) == 0 {
			continue
		}
		c, err := parseCase(raw)
		if err != nil {
			return nil, fmt.Errorf("invalid corpus case on line %d: %w", line, err)
		}
		if seen[c.ID] || len(cases) == 500 {
			return nil, fmt.Errorf("duplicate case or too many cases on line %d", line)
		}
		seen[c.ID] = true
		cases = append(cases, c)
	}
	if scan.Err() != nil || lr.N == 0 || len(cases) == 0 {
		return nil, errors.New("empty or oversized corpus")
	}
	return cases, nil
}

func parseCase(raw []byte) (Case, error) {
	var c Case
	if _, err := strictValue(raw); err != nil {
		return c, err
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	d.DisallowUnknownFields()
	if err := d.Decode(&c); err != nil {
		return c, errors.New("invalid case fields")
	}
	if !identifier.MatchString(c.ID) || !identifier.MatchString(c.Category) || strings.TrimSpace(c.Input) == "" ||
		len(c.Input) > 16000 || (c.OutputFormat != "json" && c.OutputFormat != "text") ||
		len(c.Checks) == 0 || len(c.Checks) > 40 {
		return c, errors.New("invalid case identifiers, input, format or check count")
	}
	seen := map[string]bool{}
	for i, r := range c.Checks {
		if !identifier.MatchString(r.ID) || seen[r.ID] || !validPointer(r.Path) ||
			(c.OutputFormat == "text" && r.Path != "") || (r.Trim && c.OutputFormat != "text") {
			return c, fmt.Errorf("invalid check at position %d", i+1)
		}
		seen[r.ID] = true
		if err := validateRule(r, c.OutputFormat); err != nil {
			return c, fmt.Errorf("check %d: %w", i+1, err)
		}
	}
	return c, nil
}

func validateRule(r Rule, format string) error {
	validValue := func(raw json.RawMessage) bool {
		v, err := strictValue(raw)
		_, text := v.(string)
		return err == nil && (format != "text" || text)
	}
	bounds := r.Min != nil || r.Max != nil || r.Exclusive
	switch r.Kind {
	case "equals":
		if validValue(r.Expected) && len(r.Options) == 0 && len(r.Schema) == 0 && !bounds {
			return nil
		}
	case "one_of":
		if len(r.Expected) == 0 && len(r.Schema) == 0 && !bounds && len(r.Options) > 0 && len(r.Options) <= 32 {
			for _, v := range r.Options {
				if !validValue(v) {
					return errors.New("invalid alternative")
				}
			}
			return nil
		}
	case "range":
		if format == "json" && len(r.Expected) == 0 && len(r.Options) == 0 && len(r.Schema) == 0 &&
			r.Min != nil && r.Max != nil {
			lo, lok := exactNumber(*r.Min)
			hi, hok := exactNumber(*r.Max)
			if lok && hok && (lo.Cmp(hi) < 0 || (!r.Exclusive && lo.Cmp(hi) == 0)) {
				return nil
			}
		}
	case "schema":
		if format == "json" && len(r.Expected) == 0 && len(r.Options) == 0 && !bounds {
			raw, err := strictValue(r.Schema)
			if err == nil {
				return validateSchema(raw)
			}
		}
	}
	return errors.New("invalid rule or incompatible fields")
}

func evaluate(c Case, output string) []Failure {
	var value any = output
	if c.OutputFormat == "json" {
		var err error
		value, err = strictValue([]byte(output))
		if err != nil {
			var failures []Failure
			for _, r := range c.Checks {
				failures = append(failures, Failure{r.ID, r.Path, "invalid_json", r.Critical})
			}
			return failures
		}
	}
	var failures []Failure
	for _, r := range c.Checks {
		got, exists := atPath(value, r.Path)
		reason := "missing_field"
		if exists {
			reason = compareRule(r, got)
		}
		if reason != "" {
			failures = append(failures, Failure{r.ID, r.Path, reason, r.Critical})
		}
	}
	return failures
}

func compareRule(r Rule, got any) string {
	matches := func(expected json.RawMessage) bool {
		want, _ := strictValue(expected)
		if r.Trim {
			return strings.TrimSpace(got.(string)) == strings.TrimSpace(want.(string))
		}
		return equal(got, want)
	}
	switch r.Kind {
	case "equals":
		if matches(r.Expected) {
			return ""
		}
		return "different_value_or_type"
	case "one_of":
		for _, option := range r.Options {
			if matches(option) {
				return ""
			}
		}
		return "no_accepted_alternative"
	case "range":
		value, ok := exactNumber(got)
		if !ok {
			return "expected_number"
		}
		min, _ := exactNumber(*r.Min)
		max, _ := exactNumber(*r.Max)
		l, h := value.Cmp(min), value.Cmp(max)
		if l < 0 || h > 0 || (r.Exclusive && (l == 0 || h == 0)) {
			return "outside_range"
		}
	case "schema":
		value, _ := strictValue(r.Schema)
		if !matchesSchema(value.(map[string]any), got) {
			return "schema_mismatch"
		}
	}
	return ""
}
