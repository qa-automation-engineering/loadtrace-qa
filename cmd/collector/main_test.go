package main

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func TestDockerLogsAreReducedToAllowedCounts(t *testing.T) {
	frame := func(payload string) []byte {
		header := make([]byte, 8)
		header[0] = 1
		binary.BigEndian.PutUint32(header[4:], uint32(len(payload)))
		return append(header, []byte(payload)...)
	}
	first := frame("{\"event\":\"slow_query\",\"message\":\"do not export\"}\n")
	second := frame("{\"event\":\"private-value\"}\n{\"event\":\"slow_query\"}\n")
	result := countEvents(bytes.NewReader(append(first, second...)))
	if len(result) != 1 || result["slow_query"] != 2 {
		t.Fatalf("unexpected event counts: %v", result)
	}
}
