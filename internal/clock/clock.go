// Package clock separates the time of day, which may jump, from the time that has passed.
package clock

import (
	"time"

	"golang.org/x/sys/unix"
)

type Clock interface {
	Now() time.Time
	// Uptime also counts the time in which the server was suspended.
	Uptime() time.Duration
	// Read returns both for the same moment, so that they can be compared.
	Read() (time.Time, time.Duration)
}

type System struct{}

// Now leaves out the monotonic reading. Go would otherwise compare times by it, which hides every jump of the clock.
func (System) Now() time.Time {
	return time.Now().Round(0)
}

func (s System) Read() (time.Time, time.Duration) {
	return s.Now(), s.Uptime()
}

func (System) Uptime() time.Duration {
	var passed unix.Timespec
	if err := unix.ClockGettime(unix.CLOCK_BOOTTIME, &passed); err != nil {
		panic(err) // Linux has had this clock since 2.6.39
	}

	return time.Duration(passed.Nano())
}
