// Package clock guards the manager clocks injected into services.
//
// Expiries the manager writes are judged against the manager's time,
// passed into queries as a parameter (backlog 2.165). A zero time there
// reads as 0001-01-01, which makes every expired code, link, token or
// request look live; the database's now() could not be forgotten that way.
// Checked makes such a clock fail loudly instead.
package clock

import "time"

// Checked returns now guarded: a nil clock panics at once, naming owner,
// and a clock that returns the zero time panics when it is read.
func Checked(owner string, now func() time.Time) func() time.Time {
	if now == nil {
		panic(owner + ": nil clock")
	}
	return func() time.Time {
		t := now()
		if t.IsZero() {
			panic(owner + ": the clock returned the zero time")
		}
		return t
	}
}
