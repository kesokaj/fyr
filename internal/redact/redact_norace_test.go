//go:build !race

package redact

import "time"

const (
	longLineRepeatCount  = 5000
	longLineLinearBudget = 2 * time.Second
)
