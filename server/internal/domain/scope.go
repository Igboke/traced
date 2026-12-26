package domain

import "math"

// NoCutoff disables event-time filtering for projects that keep traces forever. It is far
// below any valid Unix nanosecond timestamp, so every real span is >= NoCutoff.
const NoCutoff int64 = math.MinInt64

// Cutoff returns the inclusive oldest event time for a retention duration ending at now.
// A nil retention means keep forever and yields NoCutoff.
func Cutoff(nowUnixNano int64, retentionSeconds *int64) int64 {
	if retentionSeconds == nil {
		return NoCutoff
	}
	if *retentionSeconds > math.MaxInt64/1_000_000_000 {
		return NoCutoff
	}
	windowNanos := *retentionSeconds * 1_000_000_000
	if nowUnixNano < windowNanos {
		return NoCutoff
	}
	return nowUnixNano - windowNanos
}
