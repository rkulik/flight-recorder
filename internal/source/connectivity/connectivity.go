// Package connectivity checks whether the router answers and whether names can be looked up.
package connectivity

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/rkulik/flight-recorder/internal/source"
)

type Answer int

const (
	// Silent means that nothing came back, which some routers do on purpose.
	Silent Answer = iota
	Answered
	// Unreachable means that the network itself reported that the router is not there.
	Unreachable
)

const (
	StatusReachable   = "reachable"
	StatusUnreachable = "unreachable"
	StatusUnavailable = "check unavailable"
	StatusWorking     = "working"
	StatusFailing     = "failing"

	RouterSubject = "router"
	LookupSubject = "name lookup"
)

// Checks holds the results of one round. Router is empty if there is no default route.
type Checks struct {
	Router       string
	RouterAnswer Answer
	LookupWorks  bool
}

type Status struct {
	Status  string `json:"status"`
	Address string `json:"address,omitempty"`
}

type Source struct {
	ticks <-chan time.Time
	check func(context.Context) (Checks, error)
}

func New(ticks <-chan time.Time, check func(context.Context) (Checks, error)) *Source {
	return &Source{ticks: ticks, check: check}
}

func (*Source) Area() source.Area {
	return source.Connectivity
}

func (s *Source) Run(ctx context.Context, known map[string]json.RawMessage, emit func(source.Update)) error {
	hasAnswered := map[string]bool{}
	var last Status
	if value, isKnown := known[RouterSubject]; isKnown {
		if err := json.Unmarshal(value, &last); err != nil {
			return fmt.Errorf("decode the last status of the router: %w", err)
		}
		hasAnswered[last.Address] = last.Status != StatusUnavailable
	}
	for {
		checks, err := s.check(ctx)
		if ctx.Err() != nil {
			return nil //nolint:nilerr // the checks were cut short, so their results mean nothing
		}
		if err != nil {
			return err
		}
		update, err := describe(checks, hasAnswered)
		if err != nil {
			return err
		}
		emit(update)
		select {
		case <-ctx.Done():
			return nil
		case <-s.ticks:
		}
	}
}

func describe(checks Checks, hasAnswered map[string]bool) (source.Update, error) {
	update := source.Update{Complete: []string{""}}
	if checks.Router != "" {
		router := Status{Status: StatusUnavailable, Address: checks.Router}
		switch {
		case checks.RouterAnswer == Answered:
			hasAnswered[checks.Router] = true
			router.Status = StatusReachable
		case checks.RouterAnswer == Unreachable || hasAnswered[checks.Router]:
			router.Status = StatusUnreachable
		}
		observation, err := source.Observe(source.Connectivity, RouterSubject, router)
		if err != nil {
			return source.Update{}, err
		}
		update.Observations = append(update.Observations, observation)
	}
	lookup := Status{Status: StatusFailing}
	if checks.LookupWorks {
		lookup.Status = StatusWorking
	}
	observation, err := source.Observe(source.Connectivity, LookupSubject, lookup)
	update.Observations = append(update.Observations, observation)

	return update, err
}
