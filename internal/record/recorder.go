// Package record compares what the sources observe with what is already known and stores the differences.
package record

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"time"

	"github.com/rkulik/flight-recorder/internal/source"
	"github.com/rkulik/flight-recorder/internal/store"
)

type Recorder struct {
	Store   *store.Store
	Sources []source.Source
	BootID  string
}

type subjectKey struct {
	area    source.Area
	subject string
}

type session struct {
	recorder *Recorder
	id       int64
	known    map[subjectKey]json.RawMessage
}

type delivery struct {
	update  source.Update
	area    source.Area
	isFirst bool
	stored  chan struct{}
}

func (r *Recorder) Run(ctx context.Context) error {
	for ctx.Err() == nil {
		if err := r.runSession(ctx); err != nil && ctx.Err() == nil {
			slog.Error("the recording was interrupted and starts again", "error", err)
			time.Sleep(time.Second)
		}
	}

	return nil
}

func (r *Recorder) runSession(ctx context.Context) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	latest, err := r.Store.ReadLatest(ctx)
	if err != nil {
		return err
	}
	id, err := r.Store.BeginSession(ctx, r.BootID, time.Now())
	if err != nil {
		return err
	}
	current := &session{recorder: r, id: id, known: map[subjectKey]json.RawMessage{}}
	for _, change := range latest {
		current.known[subjectKey{change.Area, change.Subject}] = change.After
	}

	deliveries := make(chan delivery)
	failures := make(chan error, len(r.Sources))
	for _, watched := range r.Sources {
		go func() { failures <- watched.Run(ctx, createEmitter(ctx, watched.Area(), deliveries)) }()
	}
	for {
		select {
		case <-ctx.Done():
			return nil
		case err := <-failures:
			return err
		case delivered := <-deliveries:
			if err := current.store(ctx, delivered); err != nil {
				return err
			}
			close(delivered.stored)
		}
	}
}

func createEmitter(ctx context.Context, area source.Area, deliveries chan<- delivery) func(source.Update) {
	isFirst := true

	return func(update source.Update) {
		sent := delivery{update: update, area: area, isFirst: isFirst, stored: make(chan struct{})}
		isFirst = false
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
}

func (s *session) store(ctx context.Context, delivered delivery) error {
	now := time.Now()
	observed := addMissing(delivered.update, delivered.area, s.known)
	kind := store.Observed
	if delivered.isFirst {
		kind = store.FoundAfterGap
		if !s.knowsArea(delivered.area) {
			kind = store.Initial
		}
	}
	var changes []store.Change
	updated := map[subjectKey]json.RawMessage{}
	for _, observation := range observed {
		key := subjectKey{observation.Area, observation.Subject}
		before, isUpdated := updated[key]
		if !isUpdated {
			before = s.known[key]
		}
		if bytes.Equal(before, observation.Value) {
			continue
		}
		updated[key] = observation.Value
		changes = append(changes, store.Change{
			Time: now, Area: observation.Area, Subject: observation.Subject,
			Before: before, After: observation.Value, Kind: kind,
		})
	}
	if len(changes) == 0 {
		return nil
	}
	if err := s.recorder.Store.AddChanges(ctx, s.id, now, changes); err != nil {
		return err
	}
	for key, value := range updated {
		if value == nil {
			delete(s.known, key)
		} else {
			s.known[key] = value
		}
	}

	return nil
}

func (s *session) knowsArea(area source.Area) bool {
	for key := range s.known {
		if key.area == area {
			return true
		}
	}

	return false
}

func addMissing(update source.Update, area source.Area, known map[subjectKey]json.RawMessage) []source.Observation {
	if len(update.Complete) == 0 {
		return update.Observations
	}
	present := map[string]bool{}
	for _, observation := range update.Observations {
		present[observation.Subject] = true
	}
	observations := update.Observations
	for key := range known {
		if key.area == area && !present[key.subject] && hasPrefix(key.subject, update.Complete) {
			observations = append(observations, source.ObserveGone(area, key.subject))
		}
	}

	return observations
}

func hasPrefix(subject string, prefixes []string) bool {
	for _, prefix := range prefixes {
		if strings.HasPrefix(subject, prefix) {
			return true
		}
	}

	return false
}
