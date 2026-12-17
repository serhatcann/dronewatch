// Package clock lets code read the time through an interface (house rule 5), so tests can pass
// a fixed time.
package clock

import "time"

type Clock interface {
	Now() time.Time
}

type Real struct{}

func (Real) Now() time.Time { return time.Now() }
