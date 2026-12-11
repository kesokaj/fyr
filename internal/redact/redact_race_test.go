//go:build race

package redact

import "time"

const (
	longLineRepeatCount  = 500
	longLineLinearBudget = 10 * time.Second
)
