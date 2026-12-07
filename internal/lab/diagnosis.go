package lab

import "fmt"

func diagnose(observations []Observation) []Finding {
	if len(observations) == 0 {
		return []Finding{{
			Title:       "Target telemetry unavailable",
			Explanation: "Request timing alone cannot establish the fault inside the target.",
			Check:       "Correlate target traces and service metrics with the slow intervals.",
		}}
	}
	result := []Finding{}
	first := observations[0]
	pool, nplus, memory, loop := false, false, false, false
	for _, o := range observations {
		if !pool && o.PoolLimit > 0 && o.PoolInUse == o.PoolLimit && o.PeakQueue > 0 && o.MaxWaitMS > 50 {
			pool = true
			result = append(result, Finding{
				Title:       "Connection pool saturation",
				Evidence:    []string{o.ID},
				Explanation: fmt.Sprintf("All %d slots were occupied. Peak queue: %d. Longest measured wait: %.1f ms.", o.PoolLimit, o.PeakQueue, o.MaxWaitMS),
				Alternative: "Long transactions can cause saturation even when pool capacity is appropriate.",
				Check:       "Repeat the same traffic profile against the fixed pool and compare wait time and p99.",
			})
		}
		if !nplus && o.SQLPerRequest > 10 {
			nplus = true
			result = append(result, Finding{Title: "Repeated SQL reads per request", Evidence: []string{o.ID}, Explanation: fmt.Sprintf("The handler executed %d SQL reads per request.", o.SQLPerRequest), Alternative: "Some endpoints intentionally fan out across separate data stores.", Check: "Compare query count and returned data against a batch lookup."})
		}
		if !memory && o.RetainedBytes-first.RetainedBytes >= 524288 {
			memory = true
			result = append(result, Finding{Title: "Retained allocations are growing", Evidence: []string{first.ID, o.ID}, Explanation: fmt.Sprintf("Instrumented retained bytes rose from %d to %d during the run.", first.RetainedBytes, o.RetainedBytes), Alternative: "A bounded cache can exhibit a similar warm-up.", Check: "Repeat a fixed request cycle and test whether the retained set plateaus or is released."})
		}
		if !loop && o.LagMS >= 25 && o.BlockingMS >= 20 {
			loop = true
			result = append(result, Finding{Title: "Event loop lag", Evidence: []string{o.ID}, Explanation: fmt.Sprintf("Maximum event loop lag was %.1f ms and synchronous handler work took up to %.1f ms.", o.LagMS, o.BlockingMS), Alternative: "Host CPU contention or garbage collection can also delay the event loop.", Check: "Repeat with the yielding handler on the same host and inspect event loop lag."})
		}
	}
	if len(result) == 0 {
		result = append(result, Finding{Title: "No supported diagnosis reached its evidence threshold", Check: "Review the recorded telemetry and compare against a controlled run."})
	}
	return result
}
