// Package record runs the sources and stores what they observe in sessions of uninterrupted recording.
package record

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/rkulik/flight-recorder/internal/clock"
	"github.com/rkulik/flight-recorder/internal/source"
	"github.com/rkulik/flight-recorder/internal/store"
)

const (
	// Interval is the time between two signs of life.
	Interval = 30 * time.Second
	// SilenceLimit is how old the last sign of life may be before the recorder counts as not recording.
	SilenceLimit = 75 * time.Second

	jumpThreshold  = 5 * time.Second
	deleteInterval = time.Hour
	fadeAfter      = 24 * time.Hour
	retryDelay     = 5 * time.Second
	endTimeout     = 5 * time.Second

	longestRetryDelay = 5 * time.Minute
)

type Recorder struct {
	Store     *store.Store
	Sources   []source.Source
	BootID    string
	BootTime  time.Time
	Clock     clock.Clock
	Ticks     <-chan time.Time
	Retention time.Duration

	IsShuttingDown func(context.Context) bool
}

// interruption ends a session: from here on, the recorder cannot be sure to have seen everything.
type interruption struct {
	end   store.End
	cause error
	jump  *clockJump
}

func (i *interruption) Error() string {
	return fmt.Sprintf("%s: %v", i.end, i.cause)
}

type clockJump struct {
	expected time.Time
	actual   time.Time
}

type delivery struct {
	update  source.Update
	area    source.Area
	isFirst bool
	failure error
	stored  chan struct{}
}

// Run records until the context ends. Whatever interrupts the recording ends the session,
// and the next one begins with a full comparison.
func (r *Recorder) Run(ctx context.Context) error {
	previous := &interruption{end: store.Unexpected}
	for ctx.Err() == nil {
		current, err := r.beginSession(ctx, previous)
		if err != nil {
			if previous.end == store.Unexpected {
				previous.end = store.WriteFailed
			}
			slog.Error("the recording cannot be written, trying again", "error", err)
			sleep(ctx, retryDelay)

			continue
		}
		interrupted := r.runSession(ctx, current)
		if interrupted == nil {
			return r.endSession(ctx, current)
		}
		slog.Warn("the recording was interrupted and starts again", "reason", interrupted)
		if r.Clock.Uptime()-current.startedUptime < retryDelay {
			sleep(ctx, retryDelay)
		}
		previous = interrupted
	}

	return nil
}

func (r *Recorder) beginSession(ctx context.Context, previous *interruption) (*session, error) {
	latest, err := r.Store.ReadLatest(ctx)
	if err != nil {
		return nil, err
	}
	sessions, err := r.Store.ReadSessions(ctx)
	if err != nil {
		return nil, err
	}
	now, uptime := r.Clock.Read()
	begun := &session{
		store: r.Store, clock: r.Clock,
		known: map[subjectKey]json.RawMessage{}, recordedAreas: map[source.Area]bool{}, seen: map[subjectKey]time.Duration{},
		started: now, startedUptime: uptime, lastSeen: uptime, lastDeletion: uptime,
	}
	for _, change := range latest {
		if change.Subject != store.RecordingSubject {
			begun.recordedAreas[change.Area] = true
		}
		if change.After != nil {
			begun.known[subjectKey{change.Area, change.Subject}] = change.After
		}
	}
	first, err := begun.describeBeginning(r.BootID, r.BootTime, sessions, previous.jump)
	if err != nil {
		return nil, err
	}
	begun.id, err = r.Store.BeginSession(ctx, r.BootID, now, previous.end, first)

	return begun, err
}

func (r *Recorder) runSession(ctx context.Context, current *session) *interruption {
	ctx, cancel := context.WithCancel(ctx)
	deliveries := make(chan delivery)
	failures := make(chan error, len(r.Sources))
	var running sync.WaitGroup
	defer running.Wait()
	defer cancel()
	for _, watched := range r.Sources {
		known := current.listKnown(watched.Area())
		running.Go(func() { runSource(ctx, watched, known, deliveries, failures) })
	}
	for {
		select {
		case <-ctx.Done():
			return nil
		case err := <-failures:
			return &interruption{end: store.EventsLost, cause: err}
		case delivered := <-deliveries:
			if interrupted := current.checkClock(); interrupted != nil {
				return interrupted
			}
			if err := current.storeUpdate(ctx, delivered); err != nil {
				return interruptUnlessDone(ctx, err)
			}
			close(delivered.stored)
		case <-r.Ticks:
			if interrupted := current.checkClock(); interrupted != nil {
				return interrupted
			}
			if err := current.beat(ctx, r.Retention); err != nil {
				return interruptUnlessDone(ctx, err)
			}
		}
	}
}

func interruptUnlessDone(ctx context.Context, err error) *interruption {
	if ctx.Err() == nil {
		return &interruption{end: store.WriteFailed, cause: err}
	}

	return nil
}

func (r *Recorder) endSession(ctx context.Context, current *session) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), endTimeout)
	defer cancel()

	end := store.Stopped
	if r.IsShuttingDown(ctx) {
		end = store.ShutDown
	}

	return r.Store.EndSession(ctx, current.id, r.Clock.Now(), end)
}

// runSource keeps trying to start a source, because one that cannot start must not stop the others.
// One that fails later has missed something, which ends the session.
func runSource(
	ctx context.Context, watched source.Source, known map[string]json.RawMessage, deliveries chan<- delivery, failures chan<- error,
) {
	for delay := retryDelay; ; delay = min(2*delay, longestRetryDelay) {
		hasStarted := false
		err := watched.Run(ctx, known, func(update source.Update) {
			send(ctx, deliveries, delivery{update: update, area: watched.Area(), isFirst: !hasStarted})
			hasStarted = true
		})
		if err == nil || ctx.Err() != nil {
			return
		}
		if hasStarted {
			failures <- fmt.Errorf("%s: %w", watched.Area(), err)

			return
		}
		slog.Error("an area cannot be recorded, trying again", "area", watched.Area(), "error", err, "delay", delay)
		send(ctx, deliveries, delivery{area: watched.Area(), failure: err})
		sleep(ctx, delay)
	}
}

func send(ctx context.Context, deliveries chan<- delivery, sent delivery) {
	sent.stored = make(chan struct{})
	select {
	case deliveries <- sent:
	case <-ctx.Done():
		return
	}
	select {
	case <-sent.stored:
	case <-ctx.Done():
	}
}

func sleep(ctx context.Context, duration time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(duration):
	}
}
