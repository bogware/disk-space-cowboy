package ui

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// ParseAge parses durations like 90m, 24h, 7d and 2w. Empty means zero.
func ParseAge(s string) (time.Duration, error) {
	s = strings.TrimSpace(strings.ToLower(s))
	if s == "" {
		return 0, nil
	}
	mult := time.Duration(0)
	switch {
	case strings.HasSuffix(s, "d"):
		mult = 24 * time.Hour
	case strings.HasSuffix(s, "w"):
		mult = 7 * 24 * time.Hour
	}
	if mult > 0 {
		v, err := strconv.ParseFloat(strings.TrimSpace(s[:len(s)-1]), 64)
		if err != nil || v <= 0 {
			return 0, fmt.Errorf("invalid age %q (try 24h, 7d or 2w)", s)
		}
		return time.Duration(v * float64(mult)), nil
	}
	d, err := time.ParseDuration(s)
	if err != nil || d <= 0 {
		return 0, fmt.Errorf("invalid age %q (try 24h, 7d or 2w)", s)
	}
	return d, nil
}
