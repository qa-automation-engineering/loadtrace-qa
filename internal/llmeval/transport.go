package llmeval

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"
)

type Usage struct {
	Input  int64 `json:"prompt_tokens"`
	Output int64 `json:"completion_tokens"`
	Total  int64 `json:"total_tokens"`
}

type reply struct {
	Choices []struct {
		Message struct {
			Content *string `json:"content"`
		} `json:"message"`
		Delta struct {
			Content *string `json:"content"`
		} `json:"delta"`
		Finish string `json:"finish_reason"`
	} `json:"choices"`
	Usage json.RawMessage `json:"usage"`
}

type output struct {
	content string
	firstMS *float64
	usage   *Usage
}

func validateEndpoint(raw string, remote bool) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.Path == "" || u.User != nil || u.RawQuery != "" ||
		u.ForceQuery || u.Fragment != "" || (u.Scheme != "http" && u.Scheme != "https") {
		return nil, errors.New("use a complete HTTP(S) endpoint without credentials, query or fragment")
	}
	host, err := netip.ParseAddr(u.Hostname())
	if (err == nil && host.IsLoopback()) || (remote && u.Scheme == "https") {
		return u, nil
	}
	return nil, errors.New("use a literal loopback address, or explicitly allow a trusted HTTPS endpoint")
}

func client(concurrency int) *http.Client {
	t := &http.Transport{DialContext: (&net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		MaxConnsPerHost: concurrency, MaxIdleConnsPerHost: concurrency, TLSHandshakeTimeout: 5 * time.Second,
		IdleConnTimeout: 20 * time.Second, MaxResponseHeaderBytes: 64 << 10}
	return &http.Client{Transport: t, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

func readReply(raw []byte) (reply, error) {
	var r reply
	if _, err := strictValue(raw); err != nil {
		return r, err
	}
	err := json.Unmarshal(raw, &r)
	return r, err
}

func parseUsage(raw json.RawMessage) *Usage {
	var u struct {
		Input  *int64 `json:"prompt_tokens"`
		Output *int64 `json:"completion_tokens"`
		Total  *int64 `json:"total_tokens"`
	}
	if len(raw) == 0 || json.Unmarshal(raw, &u) != nil || u.Input == nil || u.Output == nil ||
		*u.Input < 0 || *u.Input > 10_000_000 || *u.Output < 0 || *u.Output > 10_000_000 {
		return nil
	}
	sum := *u.Input + *u.Output
	if u.Total != nil && *u.Total != sum {
		return nil
	}
	return &Usage{*u.Input, *u.Output, sum}
}

func getOutput(ctx context.Context, c *http.Client, target *url.URL, token string, cfg Config, model, input string) (output, error) {
	msg := map[string]any{"model": model, "messages": []map[string]string{{"role": "user", "content": input}},
		"temperature": cfg.Temperature, "max_tokens": cfg.MaxTokens, "stream": cfg.Stream, "seed": cfg.Seed}
	if cfg.Stream && cfg.StreamUsage {
		msg["stream_options"] = map[string]bool{"include_usage": true}
	}
	body, err := json.Marshal(msg)
	if err != nil {
		return output{}, errors.New("cannot_encode_request")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target.String(), bytes.NewReader(body))
	if err != nil {
		return output{}, errors.New("cannot_build_request")
	}
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	start := time.Now()
	res, err := c.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return output{}, errors.New("timeout_or_cancel")
		}
		return output{}, errors.New("transport_error")
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return output{}, errors.New("http_error")
	}
	if cfg.Stream {
		if !strings.HasPrefix(strings.ToLower(res.Header.Get("Content-Type")), "text/event-stream") {
			return output{}, errors.New("invalid_stream_type")
		}
		return readStream(res.Body, start)
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, maxBody+1))
	if err != nil {
		return output{}, errors.New("response_read_error")
	}
	r, err := readReply(raw)
	if err != nil || len(r.Choices) != 1 || r.Choices[0].Message.Content == nil || r.Choices[0].Finish != "stop" {
		return output{}, errors.New("incomplete_or_invalid_response")
	}
	return output{content: *r.Choices[0].Message.Content, usage: parseUsage(r.Usage)}, nil
}

func readStream(r io.Reader, start time.Time) (output, error) {
	var result output
	var text, data strings.Builder
	var finish bool
	wire := &io.LimitedReader{R: r, N: maxBody + 1}
	scan := bufio.NewScanner(wire)
	scan.Buffer(make([]byte, 4096), maxBody)
	for scan.Scan() {
		raw := scan.Bytes()
		if !utf8.Valid(raw) || wire.N == 0 {
			return output{}, errors.New("invalid_or_oversized_stream")
		}
		line := string(raw)
		if value, ok := strings.CutPrefix(line, "data:"); ok {
			data.WriteString(strings.TrimPrefix(value, " "))
			data.WriteByte('\n')
			continue
		}
		if line != "" || data.Len() == 0 {
			continue
		}
		event := strings.TrimSpace(data.String())
		data.Reset()
		if event == "[DONE]" {
			if !finish {
				return output{}, errors.New("incomplete_stream")
			}
			result.content = text.String()
			return result, nil
		}
		part, err := readReply([]byte(event))
		if err != nil || len(part.Choices) > 1 {
			return output{}, errors.New("invalid_stream_event")
		}
		if len(part.Usage) > 0 && string(part.Usage) != "null" {
			result.usage = parseUsage(part.Usage)
		}
		if len(part.Choices) == 0 {
			continue
		}
		q := part.Choices[0]
		if finish {
			return output{}, errors.New("content_after_stream_finish")
		}
		if q.Delta.Content != nil {
			chunk := *q.Delta.Content
			if result.firstMS == nil && strings.TrimSpace(chunk) != "" {
				x := elapsedMS(start)
				result.firstMS = &x
			}
			text.WriteString(chunk)
		}
		if q.Finish != "" {
			if q.Finish != "stop" {
				return output{}, errors.New("incomplete_stream")
			}
			finish = true
		}
	}
	return output{}, errors.New("incomplete_stream")
}

func elapsedMS(t time.Time) float64 { return float64(time.Since(t)) / float64(time.Millisecond) }
