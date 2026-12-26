// Package services watches systemd services through the events of systemd.
package services

import (
	"context"
	"errors"
	"fmt"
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
	// so a start is only recorded if it fails or takes longer than this.
	slowStart = 5 * time.Second

	checkInterval = time.Second
)

const (
	StateFailed     = "failed"
	StateRestarting = "restarting"
	StateStarting   = "starting"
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

func (*Source) Run(ctx context.Context, emit func(source.Update)) error {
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
	watcher := &watcher{connection: connection, starting: map[string]time.Time{}}
	existing, err := watcher.readAll(ctx)
	if err != nil {
		return ignoreEnd(ctx, err)
	}
	emit(existing)

	check := time.NewTicker(checkInterval)
	defer check.Stop()
	for {
		var observations []source.Observation
		var err error
		select {
		case <-ctx.Done():
			return nil
		case err := <-failures:
			return fmt.Errorf("receive service events: %w", err)
		case update := <-updates:
			observations, err = watcher.convert(ctx, update)
		case now := <-check.C:
			// The library does not report a lost connection, it just stops sending events.
			if !connection.Connected() {
				return errors.New("the connection to systemd was lost")
			}
			observations, err = watcher.observeSlowStarts(now)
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
	starting   map[string]time.Time
}

func (w *watcher) readAll(ctx context.Context) (source.Update, error) {
	units, err := w.connection.ListUnitsContext(ctx)
	if err != nil {
		return source.Update{}, fmt.Errorf("read services: %w", err)
	}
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
		delete(w.starting, update.UnitName)

		return observe(update.UnitName, Service{State: sub, Started: formatTimestamp(started)})
	}

	return w.observe(ctx, update.UnitName, active, sub)
}

func (w *watcher) observe(ctx context.Context, name string, active string, sub string) ([]source.Observation, error) {
	if active != "activating" || sub == "auto-restart" {
		delete(w.starting, name)
	}
	switch active {
	case "active":
		property, err := w.connection.GetUnitPropertyContext(ctx, name, "ActiveEnterTimestamp")
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", name, err)
		}
		started, _ := property.Value.Value().(uint64)

		return observe(name, Service{State: sub, Started: formatTimestamp(started)})
	case "failed":
		return observe(name, Service{State: StateFailed, Result: w.readResult(ctx, name)})
	case "activating":
		if sub == "auto-restart" {
			return observe(name, Service{State: StateRestarting, Result: w.readResult(ctx, name)})
		}
		if _, isKnown := w.starting[name]; !isKnown {
			w.starting[name] = time.Now()
		}
	case "inactive":
		return []source.Observation{source.ObserveGone(source.Services, name)}, nil
	}

	return nil, nil
}

func (w *watcher) observeSlowStarts(now time.Time) ([]source.Observation, error) {
	var observations []source.Observation
	for name, since := range w.starting {
		if now.Sub(since) < slowStart {
			continue
		}
		observed, err := observe(name, Service{State: StateStarting})
		if err != nil {
			return nil, err
		}
		observations = append(observations, observed...)
	}

	return observations, nil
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
