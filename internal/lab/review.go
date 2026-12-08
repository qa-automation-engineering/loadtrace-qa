package lab

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

type reviewInput struct {
	Summary      Summary       `json:"summary"`
	Windows      []Window      `json:"windows"`
	Observations []Observation `json:"observations"`
}

func reviewEvidence(run Run) reviewInput {
	for i := range run.Windows {
		run.Windows[i].Slowest = nil
	}
	return reviewInput{run.Overall, run.Windows, run.Observations}
}

func reviewPreview(store *Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		run, err := store.Run(r.PathValue("id"))
		if err != nil {
			failed(w, err)
			return
		}
		output(w, 200, reviewEvidence(run))
	}
}

func reviewSubmit(store *Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		run, err := store.Run(r.PathValue("id"))
		if err != nil {
			failed(w, err)
			return
		}
		var req struct {
			Provider string
			Confirm  bool
		}
		if !readJSON(w, r, &req) {
			return
		}
		if !run.Terminal() || !req.Confirm || len(run.Observations) == 0 {
			problem(w, 409, "review_precondition", "confirm", "A completed run, target evidence and explicit approval are required.")
			return
		}
		review, err := requestReview(r, req.Provider, reviewEvidence(run))
		if err != nil {
			problem(w, 502, "review_unavailable", "provider", err.Error())
			return
		}
		run.AIReview = review
		run.Sequence++
		if err = store.update(run); err != nil {
			failed(w, err)
			return
		}
		output(w, 200, run)
	}
}

var reviewClient = &http.Client{Timeout: 25 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func requestReview(r *http.Request, provider string, input reviewInput) (string, error) {
	payload, err := json.Marshal(input)
	if err != nil {
		return "", err
	}
	if len(payload) > 90000 {
		return "", errors.New("numeric evidence exceeds the review size limit")
	}
	prompt := "Analyze the following numeric performance observations. Return only JSON with fields hypothesis (string), alternative (string), check (string), evidence (array of observation IDs). Cite only given IDs. Do not prescribe actions beyond a controlled verification. Data: " + string(payload)
	requestBody := map[string]any{"messages": []map[string]string{{"role": "user", "content": prompt}}}
	var endpoint, key, model string
	switch provider {
	case "openai":
		endpoint, key, model = "https://api.openai.com/v1/chat/completions", os.Getenv("OPENAI_API_KEY"), os.Getenv("LOADTRACE_OPENAI_MODEL")
		requestBody["response_format"] = map[string]string{"type": "json_object"}
	case "claude":
		endpoint, key, model = "https://api.anthropic.com/v1/messages", os.Getenv("ANTHROPIC_API_KEY"), os.Getenv("LOADTRACE_CLAUDE_MODEL")
		requestBody["max_tokens"] = 600
	case "ollama":
		origin := os.Getenv("LOADTRACE_OLLAMA_ORIGIN")
		if !validOrigin(origin) {
			return "", errors.New("configure the Ollama origin first")
		}
		endpoint, model = origin+"/api/chat", os.Getenv("LOADTRACE_OLLAMA_MODEL")
		requestBody["stream"], requestBody["format"] = false, "json"
	default:
		return "", errors.New("unsupported review provider")
	}
	if model == "" || (key == "" && provider != "ollama") {
		return "", errors.New("provider model or credential is not configured")
	}
	requestBody["model"] = model
	body, err := json.Marshal(requestBody)
	if err != nil {
		return "", err
	}
	request, err := http.NewRequestWithContext(r.Context(), http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	request.Header.Set("Content-Type", "application/json")
	switch provider {
	case "openai":
		request.Header.Set("Authorization", "Bearer "+key)
	case "claude":
		request.Header.Set("x-api-key", key)
		request.Header.Set("anthropic-version", "2023-06-01")
	}
	response, err := reviewClient.Do(request)
	if err != nil {
		return "", errors.New("provider unavailable")
	}
	defer response.Body.Close()
	if response.StatusCode != 200 {
		return "", fmt.Errorf("provider returned HTTP %d", response.StatusCode)
	}
	var reply struct {
		Choices []struct{ Message struct{ Content string } }
		Content []struct{ Text string }
		Message struct{ Content string }
	}
	err = json.NewDecoder(io.LimitReader(response.Body, 65536)).Decode(&reply)
	if err != nil {
		return "", errors.New("invalid provider response")
	}
	value := reply.Message.Content
	if provider == "openai" && len(reply.Choices) > 0 {
		value = reply.Choices[0].Message.Content
	}
	if provider == "claude" && len(reply.Content) > 0 {
		value = reply.Content[0].Text
	}
	var review struct {
		Hypothesis, Alternative, Check string
		Evidence                       []string
	}
	err = json.Unmarshal([]byte(value), &review)
	if err != nil || len(value) > 4000 || len(review.Evidence) == 0 || review.Hypothesis == "" || review.Alternative == "" || review.Check == "" {
		return "", errors.New("provider did not return a valid evidence-linked review")
	}
	known := map[string]bool{}
	for _, o := range input.Observations {
		known[o.ID] = true
	}
	for _, id := range review.Evidence {
		if !known[id] {
			return "", errors.New("provider cited an unknown observation")
		}
	}
	return fmt.Sprintf("%s Evidence: %s. Alternative: %s. Verify: %s", review.Hypothesis, strings.Join(review.Evidence, ", "), review.Alternative, review.Check), nil
}
