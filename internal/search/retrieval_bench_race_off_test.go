//go:build !race

package search

import "time"

// retrievalBenchWarmP95Budget is the production non-race warm p95 latency budget.
const retrievalBenchWarmP95Budget = 100 * time.Millisecond
