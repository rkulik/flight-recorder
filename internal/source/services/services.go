// Package services watches systemd services through the events of systemd.
package services

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/coreos/go-systemd/v22/dbus"

	"github.com/rkulik/flight-recorder/internal/source"
)

const (
	unitSuffix = ".service"
	eventQueue = 4096

	// Jobs that run every few minutes for a moment would bury everything else,
	// so they are only recorded if they fail or take longer than this.
	shortRun = 5 * time.Second

	checkInterval = time.Second

	// The library may deliver events in the wrong order if there are many at once,
	// so everything is read again after a burst, and now and then to be sure.
	burst           = 50
	calmAfterBurst  = 2 * time.Second
	refreshInterval = 5 * time.Minute
)

const (
	StateFailed     = "failed"
	StateRestarting = "restarting"
	StateStarting   = "starting"
	StateRunning    = "running"

	ResultSuccess = "success"
)

// Service describes a service that is not stopped: a stopped one is gone.
type Service struct {
	State   string `json:"state"`
	Result  string `json:"result,omitempty"`
	Started string `json:"started,omitempty"`
}

type Source struct{}

func New() *Source {
	return &Source{}
}

func (*Source) Area() source.Area {
	return source.Services
}

func (*Source) Run(ctx context.Context, _ map[string]json.RawMessage, emit func(source.Update)) error {
	connection, err := dbus.NewSystemConnectionContext(ctx)
	if err != nil {
		return fmt.Errorf("connect to systemd: %w", err)
	}
	defer connection.Close()
	updates := make(chan *dbus.PropertiesUpdate, eventQueue)
	failures := make(chan error, 1)
	connection.SetPropertiesSubscriber(updates, failures)
	if err := connection.Subscribe(); err != nil {
		return fmt.Errorf("subscribe to service events: %w", err)
	}
	watcher := &watcher{connection: connection, pending: map[string]job{}}
	existing, err := watcher.readAll(ctx)
	if err != nil {
		return ignoreEnd(ctx, err)
	}
	emit(existing)

	check := time.NewTicker(checkInterval)
	defer check.Stop()
	recent, lastEvent, lastRead := 0, time.Now(), time.Now()
	for {
		var observations []source.Observation
		var err error
		select {
		case <-ctx.Done():
			return nil
		case err := <-failures:
			return fmt.Errorf("receive service events: %w", err)
		case update := <-updates:
			recent++
			lastEvent = time.Now()
			observations, err = watcher.convert(ctx, update)
		case now := <-check.C:
			// The library does not report a lost connection, it just stops sending events.
			if !connection.Connected() {
				return errors.New("the connection to systemd was lost")
			}
			isCalm := now.Sub(lastEvent) >= calmAfterBurst
			if isCalm && recent >= burst || now.Sub(lastRead) >= refreshInterval {
				all, err := watcher.readAll(ctx)
				if err != nil {
					return ignoreEnd(ctx, err)
				}
				emit(all)
				recent, lastRead = 0, now

				continue
			}
			if isCalm {
				recent = 0
			}
			observations, err = watcher.observeLongJobs(now)
		}
		if err != nil {
			return ignoreEnd(ctx, err)
		}
		if len(observations) > 0 {
			emit(source.Update{Observations: observations})
		}
	}
}

// IsShuttingDown tells a shutdown of the server from a stop of the recorder alone.
func IsShuttingDown(ctx context.Context) bool {
	connection, err := dbus.NewSystemConnectionContext(ctx)
	if err != nil {
		return false
	}
	defer connection.Close()
	state, err := connection.GetManagerPropertyContext(ctx, "SystemState")

	return err == nil && state == strconv.Quote("stopping")
}

type watcher struct {
	connection *dbus.Conn
	pending    map[string]job
}

// job is a start that may turn out to be a short run.
type job struct {
	since   time.Time
	service Service
}

func (w *watcher) readAll(ctx context.Context) (source.Update, error) {
	units, err := w.connection.ListUnitsContext(ctx)
	if err != nil {
		return source.Update{}, fmt.Errorf("read services: %w", err)
	}
	w.pending = map[string]job{}
	update := source.Update{Complete: []string{""}}
	for _, unit := range units {
		if !strings.HasSuffix(unit.Name, unitSuffix) {
			continue
		}
		observations, err := w.observe(ctx, unit.Name, unit.ActiveState, unit.SubState)
		if err != nil {
			return source.Update{}, err
		}
		for _, observation := range observations {
			if observation.Value != nil {
				update.Observations = append(update.Observations, observation)
			}
		}
	}

	return update, nil
}

func (w *watcher) convert(ctx context.Context, update *dbus.PropertiesUpdate) ([]source.Observation, error) {
	active, isActive := update.Changed["ActiveState"].Value().(string)
	sub, isSub := update.Changed["SubState"].Value().(string)
	if !strings.HasSuffix(update.UnitName, unitSuffix) || !isActive || !isSub {
		return nil, nil
	}
	if started, isStarted := update.Changed["ActiveEnterTimestamp"].Value().(uint64); isStarted && active == "active" {
		return w.observeActive(ctx, update.UnitName, sub, started)
	}

	return w.observe(ctx, update.UnitName, active, sub)
}

func (w *watcher) observe(ctx context.Context, name string, active string, sub string) ([]source.Observation, error) {
	switch active {
	case "active", "reloading", "refreshing":
		if active != "active" {
			sub = StateRunning
		}
		started, err := w.readTimestamp(ctx, name, "ActiveEnterTimestamp")
		if err != nil || started == 0 {
			return nil, err
		}

		return w.observeActive(ctx, name, sub, started)
	case "failed":
		delete(w.pending, name)

		return observe(name, Service{State: StateFailed, Result: w.readResult(ctx, name)})
	case "activating":
		if sub == "auto-restart" {
			delete(w.pending, name)

			return observe(name, Service{State: StateRestarting, Result: w.readResult(ctx, name)})
		}
		begun, err := w.readTimestamp(ctx, name, "InactiveExitTimestamp")
		if err != nil || begun == 0 {
			return nil, err
		}

		return w.observeUnlessShort(name, time.UnixMicro(int64(begun)), Service{State: StateStarting}) //nolint:gosec // a time in this century fits
	case "inactive":
		delete(w.pending, name)

		return []source.Observation{source.ObserveGone(source.Services, name)}, nil
	}

	return nil, nil
}

func (w *watcher) observeActive(ctx context.Context, name string, sub string, started uint64) ([]source.Observation, error) {
	service := Service{State: sub, Started: formatTimestamp(started)}
	since := time.UnixMicro(int64(started)) //nolint:gosec // a time in this century fits
	if time.Since(since) >= shortRun || !w.isStartedByTimer(ctx, name) {
		delete(w.pending, name)

		return observe(name, service)
	}

	return w.observeUnlessShort(name, since, service)
}

func (w *watcher) observeUnlessShort(name string, since time.Time, service Service) ([]source.Observation, error) {
	if time.Since(since) >= shortRun {
		delete(w.pending, name)

		return observe(name, service)
	}
	w.pending[name] = job{since: since, service: service}

	return nil, nil
}

func (w *watcher) observeLongJobs(now time.Time) ([]source.Observation, error) {
	var observations []source.Observation
	for name, waiting := range w.pending {
		if now.Sub(waiting.since) < shortRun {
			continue
		}
		delete(w.pending, name)
		observed, err := observe(name, waiting.service)
		if err != nil {
			return nil, err
		}
		observations = append(observations, observed...)
	}

	return observations, nil
}

func (w *watcher) isStartedByTimer(ctx context.Context, name string) bool {
	property, err := w.connection.GetUnitPropertyContext(ctx, name, "TriggeredBy")
	if err != nil {
		return false
	}
	units, _ := property.Value.Value().([]string)

	return slices.ContainsFunc(units, func(unit string) bool { return strings.HasSuffix(unit, ".timer") })
}

// readTimestamp returns 0 if the service has ended and been unloaded in the meantime, which the next event tells.
func (w *watcher) readTimestamp(ctx context.Context, name string, property string) (uint64, error) {
	read, err := w.connection.GetUnitPropertyContext(ctx, name, property)
	if err != nil {
		return 0, fmt.Errorf("read %s: %w", name, err)
	}
	timestamp, _ := read.Value.Value().(uint64)

	return timestamp, nil
}

// readResult returns nothing if the service has moved on in the meantime, which the next event tells.
func (w *watcher) readResult(ctx context.Context, name string) string {
	property, err := w.connection.GetServicePropertyContext(ctx, name, "Result")
	if err != nil {
		return ""
	}
	result, _ := property.Value.Value().(string)

	return result
}

func observe(name string, service Service) ([]source.Observation, error) {
	observation, err := source.Observe(source.Services, name, service)
	if err != nil {
		return nil, err
	}

	return []source.Observation{observation}, nil
}

func formatTimestamp(microseconds uint64) string {
	return time.UnixMicro(int64(microseconds)).UTC().Format("2006-01-02T15:04:05.000Z07:00") //nolint:gosec // a time in this century fits
}

func ignoreEnd(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return nil //nolint:nilerr // the error only says that the recorder is stopping
	}

	return err
}
