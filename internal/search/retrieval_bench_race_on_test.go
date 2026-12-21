//go:build race

package search

import "time"

// retrievalBenchWarmP95Budget is scaled under -race to avoid scheduler-load flakes.
const retrievalBenchWarmP95Budget = 400 * time.Millisecond
