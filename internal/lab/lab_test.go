package lab

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestImportFormats(t *testing.T) {
	tests := []struct{ name, source, path string }{
		{"OpenAPI YAML", "openapi: 3.1.0\npaths:\n  /orders/{id}:\n    parameters:\n      - in: path\n        name: id\n        required: true\n        schema: {type: integer, minimum: 3}\n    get: {}\n", "/orders/3"},
		{"Swagger JSON", `{"swagger":"2.0","basePath":"/v1","paths":{"/orders":{"get":{}}}}`, "/v1/orders"},
		{"HAR", `{"log":{"version":"1.2","entries":[{"request":{"method":"GET","url":"https://example.test/orders","headers":[{"name":"Authorization","value":"sentinel-secret"},{"name":"Cookie","value":"sentinel-secret"}]}}]}}`, "/orders"},
		{"Postman", `{"info":{"schema":"https://schema.getpostman.com/json/collection/v2.1.0/collection.json"},"item":[{"item":[{"request":{"method":"GET","url":"{{baseUrl}}/orders"}}]}]}`, "/orders"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s, err := Import([]byte(tt.source))
			if err != nil {
				t.Fatal(err)
			}
			if len(s.Steps) != 1 || s.Steps[0].Path != tt.path || len(s.ID) != 64 {
				t.Fatalf("unexpected scenario: %+v", s)
			}
			encoded, _ := json.Marshal(s)
			if strings.Contains(string(encoded), "sentinel-secret") {
				t.Fatal("secret retained in imported scenario")
			}
		})
	}
}

func TestInvalidImports(t *testing.T) {
	for _, document := range []string{
		"openapi: 3.2.0\npaths: {}",
		`{"swagger":"2.0","paths":{"/{id}":{"get":{}}}}`,
		`{"log":{"version":"1.2","entries":[{"request":{"method":"GET","url":"https://x.test/a?token=x"}}]}}`,
		`{"info":{"schema":"https://schema.getpostman.com/json/collection/v2.1.0/collection.json"},"item":[{"request":{"method":"GET","url":"https://x.test","body":{"mode":"file"}}}]}`,
		`{"openapi":"3.1.0","paths":{"/a":{"$ref":"#/paths/~1a"}}}`,
	} {
		if _, err := Import([]byte(document)); err == nil {
			t.Fatalf("invalid input accepted: %s", document)
		}
	}
}

func TestNearestRank(t *testing.T) {
	var s samples
	for i := 100; i > 0; i-- {
		s.add(float64(i), "200")
	}
	got := s.summary(5)
	if got.Count != 100 || got.RPS != 20 || got.P50 != 50 || got.P90 != 90 || got.P95 != 95 || got.P99 != 99 {
		t.Fatalf("%+v", got)
	}
}

func TestRestartAndExports(t *testing.T) {
	path := filepath.Join(t.TempDir(), "history.sqlite")
	store, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	s := Scenario{Steps: []Step{{Method: "GET", Path: "/test"}}}
	if err = validateScenario(&s); err != nil {
		t.Fatal(err)
	}
	if err = store.PutScenario(s); err != nil {
		t.Fatal(err)
	}
	r := Run{ID: "first", State: "running", Created: time.Now(), Config: Request{Scenario: s.ID, Revision: "<script>alert(1)</script>"}, Overall: Summary{P99: 123.45}}
	if err = store.insert(r, "key"); err != nil {
		t.Fatal(err)
	}
	if err = store.Close(); err != nil {
		t.Fatal(err)
	}
	store, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	saved, err := store.Scenario(s.ID)
	if err != nil || saved.ID != s.ID {
		t.Fatalf("scenario failed to survive restart: %+v %v", saved, err)
	}
	snapshot, err := store.Run(r.ID)
	if err != nil || snapshot.State != "interrupted" {
		t.Fatalf("run failed recovery: %+v %v", snapshot, err)
	}
	for _, format := range []string{"html", "md", "pdf"} {
		data, _, err := Report(snapshot, nil, format)
		if err != nil || len(data) < 100 {
			t.Fatalf("%s export: %v", format, err)
		}
		if strings.Contains(string(data), "<script>") {
			t.Fatal("raw markup in report")
		}
		if format == "pdf" && !strings.HasPrefix(string(data), "%PDF-") {
			t.Fatal("missing PDF header")
		}
	}
}

func TestDiagnosisRejectsIncidentalLag(t *testing.T) {
	if got := diagnose([]Observation{{ID: "a", LagMS: 80}}); len(got) != 1 || got[0].Title == "Event loop lag" {
		t.Fatalf("unexpected diagnosis: %v", got)
	}
	if got := diagnose([]Observation{{ID: "a", LagMS: 80, BlockingMS: 29}}); len(got) != 1 || got[0].Title != "Event loop lag" {
		t.Fatalf("missing diagnosis: %v", got)
	}
}

func TestComparisonContract(t *testing.T) {
	r := Run{State: "completed", Engine: "k6", Config: Request{Target: "demo", Demo: "pool", Profile: "ramp", Rate: 35, Seconds: 9}, Overall: Summary{P99: 200}}
	next := r
	next.Config.Demo = "pool-fixed"
	next.Overall.P99 = 100
	comparison := Compare(r, next)
	if !comparison.Comparable || comparison.DeltaMS != -100 || comparison.DeltaPercent == nil || *comparison.DeltaPercent != -50 {
		t.Fatal(fmt.Sprint(comparison))
	}
	next.Config.Rate = 20
	if Compare(r, next).Comparable {
		t.Fatal("different load profiles must not be compared")
	}
}
