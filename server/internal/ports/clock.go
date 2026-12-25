package ports

import "time"

// Clock is the application's only source of wall-clock time.
type Clock interface {
	Now() time.Time
}
