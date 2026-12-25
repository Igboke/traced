package system

import "time"

// Clock is the real wall-clock adapter.
type Clock struct{}

// Now returns the current local time.
func (Clock) Now() time.Time {
	return time.Now()
}
