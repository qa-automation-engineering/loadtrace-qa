// Collector exposes bounded, numeric observations for one operator-selected
// Docker container. The application never receives the Docker socket.
package main

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"
)

var containerID = regexp.MustCompile(`^[a-f0-9]{64}$`)
var permittedEvents = map[string]bool{"pool_queue_full": true, "slow_query": true, "connection_timeout": true}

type stats struct {
	CPU struct {
		Usage struct {
			Total uint64 `json:"total_usage"`
		} `json:"cpu_usage"`
	} `json:"cpu_stats"`
	Memory   struct{ Usage uint64 } `json:"memory_stats"`
	Networks map[string]struct {
		RX uint64 `json:"rx_bytes"`
		TX uint64 `json:"tx_bytes"`
	}
}

func main() {
	id := os.Getenv("LOADTRACE_CONTAINER_ID")
	if !containerID.MatchString(id) {
		log.Fatal("LOADTRACE_CONTAINER_ID must be the full Docker container ID")
	}
	path := os.Getenv("LOADTRACE_DOCKER_SOCKET")
	if path == "" {
		path = "/var/run/docker.sock"
	}
	dialer := net.Dialer{Timeout: 300 * time.Millisecond}
	client := &http.Client{Timeout: 1200 * time.Millisecond, Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return dialer.DialContext(ctx, "unix", path)
	}}}
	target := "http://docker/containers/" + id
	mux := http.NewServeMux()
	mux.HandleFunc("GET /observe", func(w http.ResponseWriter, r *http.Request) {
		var data stats
		body, err := get(r.Context(), client, target+"/stats?stream=false&one-shot=true")
		if err != nil {
			http.Error(w, "container stats unavailable", http.StatusBadGateway)
			return
		}
		err = json.NewDecoder(io.LimitReader(body, 1<<20)).Decode(&data)
		body.Close()
		if err != nil {
			http.Error(w, "container stats unavailable", http.StatusBadGateway)
			return
		}
		var rx, tx uint64
		for _, network := range data.Networks {
			rx += network.RX
			tx += network.TX
		}
		events := map[string]uint64{}
		logs, err := get(r.Context(), client, target+"/logs?stdout=true&stderr=true&tail=100&since="+
			time.Now().Add(-20*time.Second).UTC().Format(time.RFC3339))
		if err == nil {
			events = countEvents(io.LimitReader(logs, 128<<10))
			logs.Close()
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"at": time.Now().UTC(), "cpu_seconds": float64(data.CPU.Usage.Total) / 1e9, "container_memory_bytes": data.Memory.Usage,
			"rx_bytes": rx, "tx_bytes": tx, "log_events": events,
		})
	})
	bind := os.Getenv("LOADTRACE_COLLECTOR_BIND")
	if bind == "" {
		bind = "127.0.0.1:8090"
	}
	service := &http.Server{Addr: bind, Handler: mux, ReadHeaderTimeout: 2 * time.Second, WriteTimeout: 4 * time.Second, IdleTimeout: 15 * time.Second}
	log.Fatal(service.ListenAndServe())
}

func get(ctx context.Context, client *http.Client, uri string) (io.ReadCloser, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, uri, nil)
	if err != nil {
		return nil, err
	}
	response, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	if response.StatusCode != 200 {
		response.Body.Close()
		return nil, errors.New("Docker endpoint refused")
	}
	return response.Body, nil
}

func countEvents(logs io.Reader) map[string]uint64 {
	events := map[string]uint64{}
	header := make([]byte, 8)
	for {
		if _, err := io.ReadFull(logs, header); err != nil || (header[0] != 1 && header[0] != 2) {
			break
		}
		length := binary.BigEndian.Uint32(header[4:])
		if length > 16384 {
			break
		}
		data := make([]byte, length)
		if _, err := io.ReadFull(logs, data); err != nil {
			break
		}
		for _, line := range strings.Split(string(data), "\n") {
			var event struct{ Event string }
			if json.Unmarshal([]byte(line), &event) == nil && permittedEvents[event.Event] {
				events[event.Event]++
			}
		}
	}
	return events
}
