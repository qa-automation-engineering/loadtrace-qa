package llmeval

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestStrictQualityChecks(t *testing.T) {
	const raw = `{"id":"case","category":"invoice","input":"private prompt","output_format":"json","checks":[{"id":"amount","kind":"equals","path":"/amount","expected":9007199254740993},{"id":"currency","kind":"equals","path":"/currency","expected":"RUB","critical":true},{"id":"status","kind":"one_of","path":"/status","options":["paid","settled"]},{"id":"quantity","kind":"range","path":"/qty","min":1,"max":3},{"id":"nullable","kind":"equals","path":"/note","expected":null}]}`
	fixture, err := parseCase([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	gold := `{"status":"paid","note":null,"currency":"RUB","amount":9007199254740993,"qty":3}`
	cases := []struct{ name, reply, fail string }{
		{"gold", gold, ""},
		{"alternate", strings.Replace(gold, "paid", "settled", 1), ""},
		{"precision", strings.Replace(gold, "9007199254740993", "9007199254740992", 1), "amount"},
		{"type", strings.Replace(gold, "9007199254740993", `"9007199254740993"`, 1), "amount"},
		{"out of range", strings.Replace(gold, `"qty":3`, `"qty":3.00001`, 1), "quantity"},
		{"wrong currency", strings.Replace(gold, "RUB", "USD", 1), "currency"},
		{"missing nullable", strings.Replace(gold, `"note":null,`, "", 1), "nullable"},
		{"duplicate", strings.Replace(gold, `"note":null,`, `"note":null,"note":null,`, 1), "amount"},
		{"second object", gold + `{}`, "amount"},
		{"surrounding text", "Answer: " + gold, "amount"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := evaluate(fixture, tc.reply)
			if tc.fail == "" && len(got) != 0 || tc.fail != "" && (len(got) == 0 || got[0].Rule != tc.fail) {
				t.Fatalf("unexpected failures: %+v", got)
			}
			if tc.name == "wrong currency" && !got[0].Critical {
				t.Fatal("critical flag lost")
			}
		})
	}
	_, err = LoadCases(strings.NewReader(raw + "\n" + raw + "\n"))
	if err == nil {
		t.Fatal("duplicate case id accepted")
	}
}

func TestTextAndRestrictedSchema(t *testing.T) {
	fixture, err := parseCase([]byte(`{"id":"ticket","category":"support","input":"example","output_format":"text","checks":[{"id":"label","kind":"one_of","options":["billing","payments"],"trim_space":true}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(evaluate(fixture, "  payments\n")) != 0 || len(evaluate(fixture, "billing or payments")) == 0 {
		t.Fatal("text checks must accept complete approved alternatives")
	}
	ref := `{"type":"object","$ref":"https://unsupported.invalid/schema"}`
	raw, err := strictValue([]byte(ref))
	if err != nil {
		t.Fatal(err)
	}
	if validateSchema(raw) == nil {
		t.Fatal("schema references must be rejected")
	}
}

func TestStreamAndUsageSemantics(t *testing.T) {
	empty := "data: {\"choices\":[{\"delta\":{\"role\":\"assistant\",\"content\":\" \"}}]}\r\n\r\n"
	chunk := "data: {\"choices\":[{\"delta\":\n" +
		"data: {\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}\n\n"
	usage := "data: {\"choices\":[],\"usage\":{\"prompt_tokens\":1,\"completion_tokens\":2}}\n\n"
	stop := "data: [DONE]\n\n"
	got, err := readStream(strings.NewReader(empty+chunk+usage+stop), time.Now())
	if err != nil || got.content != " ok" || got.firstMS == nil || got.usage == nil || got.usage.Total != 3 {
		t.Fatalf("unexpected stream result: %#v %v", got, err)
	}
	for _, input := range []string{empty + chunk, empty + stop, strings.ReplaceAll(empty+chunk+stop, "stop", "length"), empty + chunk + chunk + stop} {
		if _, err := readStream(strings.NewReader(input), time.Now()); err == nil {
			t.Fatal("accepted incomplete or invalid SSE stream")
		}
	}
	got, err = readStream(strings.NewReader(empty+chunk+stop), time.Now())
	if err != nil || got.usage != nil {
		t.Fatal("absent usage must remain unknown")
	}
}

func TestHTTPMetricsAndLocality(t *testing.T) {
	cases := []struct {
		name         string
		status       int
		body, reason string
	}{
		{"valid", 200, `{"choices":[{"message":{"content":"yes"},"finish_reason":"stop"}]}`, ""},
		{"limited", 429, "private provider error", "http_error"},
		{"truncated", 200, `{"choices":[{"message":{"content":"yes"},"finish_reason":"length"}]}`, "incomplete_or_invalid_response"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				fmt.Fprint(w, tc.body)
			}))
			defer s.Close()
			u, err := validateEndpoint(s.URL+"/chat", false)
			if err != nil {
				t.Fatal(err)
			}
			got, err := getOutput(context.Background(), client(1), u, "", Config{}, "test", "input")
			if tc.reason == "" {
				if err != nil || got.content != "yes" || got.firstMS != nil || got.usage != nil {
					t.Fatalf("%v %#v", err, got)
				}
			} else if err == nil || err.Error() != tc.reason {
				t.Fatalf("want %s, got %v", tc.reason, err)
			}
		})
	}
	if _, err := validateEndpoint("http://127.0.0.1:8000/chat?key=private", false); err == nil {
		t.Fatal("endpoint query accepted")
	}
	var reached bool
	redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { reached = true }))
	defer redirect.Close()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, redirect.URL, http.StatusTemporaryRedirect)
	}))
	defer s.Close()
	u, _ := validateEndpoint(s.URL+"/chat", false)
	if _, err := getOutput(context.Background(), client(1), u, "test", Config{}, "model", "data"); err == nil || reached {
		t.Fatal("followed a cross-origin redirect")
	}
}

func TestGateRefusesSmallSamplesAndMissingUsage(t *testing.T) {
	f := 100.0
	policy := Config{MinCoveragePct: 95, Policies: Budget{P95FullMS: &f, MeanTokens: &f}}
	run := Run{Attempts: []Attempt{{Status: "correct", CaseID: "a", FullMS: &f}}}
	report := Assess(policy, run, nil, nil, "block")
	if report.Verdict != "insufficient_data" || len(report.Initial.Missing) != 2 {
		t.Fatalf("weak evidence accepted: %+v", report.Initial)
	}
}
