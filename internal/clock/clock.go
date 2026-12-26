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
}

type System struct{}

func (System) Now() time.Time {
	return time.Now()
}

func (System) Uptime() time.Duration {
	var passed unix.Timespec
	if err := unix.ClockGettime(unix.CLOCK_BOOTTIME, &passed); err != nil {
		panic(err) // Linux has had this clock since 2.6.39
	}

	return time.Duration(passed.Nano())
}
