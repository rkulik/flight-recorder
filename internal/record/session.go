package record

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/rkulik/flight-recorder/internal/clock"
	"github.com/rkulik/flight-recorder/internal/source"
	"github.com/rkulik/flight-recorder/internal/store"
)

type subjectKey struct {
	area    source.Area
	subject string
}

type session struct {
	store         *store.Store
	clock         clock.Clock
	id            int64
	known         map[subjectKey]json.RawMessage
	recordedAreas map[source.Area]bool
	started       time.Time
	startedUptime time.Duration
	lastSeen      time.Duration
	lastDeletion  time.Duration
}

// checkClock compares the time of day with the time that has passed since the session began.
func (s *session) checkClock() *interruption {
	now, uptime := s.clock.Read()
	expected := s.started.Add(uptime - s.startedUptime)
	if now.Sub(expected).Abs() > jumpThreshold {
		jump := &clockJump{expected: expected, actual: now}

		return &interruption{end: store.ClockJumped, cause: errors.New("the clock was changed"), jump: jump}
	}
	if uptime-s.lastSeen > SilenceLimit {
		return &interruption{end: store.WasSuspended, cause: errors.New("the recorder stood still")}
	}

	return nil
}

func (s *session) beat(ctx context.Context, retention time.Duration) error {
	// The last measurement or change may just have been a sign of life.
	if s.clock.Uptime()-s.lastSeen >= Interval/2 {
		if err := s.write(ctx, nil, nil); err != nil {
			return err
		}
	}
	if s.lastSeen-s.lastDeletion < deleteInterval {
		return nil
	}
	s.lastDeletion = s.lastSeen

	return s.store.DeleteBefore(ctx, s.clock.Now().Add(-retention))
}

type boot struct {
	Started          string `json:"started"`
	PreviousShutdown string `json:"previous_shutdown,omitempty"`
}

// storeStart records a start of the server unless an earlier session already did.
func (s *session) storeStart(ctx context.Context, bootID string, started time.Time, earlier []store.Session) error {
	described, kind := boot{Started: started.Format(time.RFC3339)}, store.Initial
	if len(earlier) > 0 {
		last := earlier[len(earlier)-1]
		if last.BootID == bootID {
			return nil
		}
		described.PreviousShutdown, kind = describeShutdown(last.End), store.FoundAfterGap
	}
	encoded, err := json.Marshal(described)
	if err != nil {
		return err
	}
	key := subjectKey{source.System, store.BootSubject}

	return s.write(ctx, []store.Change{{
		Time: s.started, Area: key.area, Subject: key.subject, Before: s.known[key], After: encoded, Kind: kind,
	}}, nil)
}

// describeShutdown cannot tell what happened after the recorder was stopped on its own.
func describeShutdown(end store.End) string {
	switch end {
	case store.ShutDown:
		return "clean"
	case store.Stopped:
		return "unknown"
	default:
		return "not clean"
	}
}

func (s *session) storeJump(ctx context.Context, jump clockJump) error {
	before, err := encodeTime(jump.expected)
	if err != nil {
		return err
	}
	after, err := encodeTime(jump.actual)
	if err != nil {
		return err
	}

	return s.write(ctx, []store.Change{{
		Time: jump.actual, Area: source.System, Subject: store.ClockSubject, Before: before, After: after, Kind: store.Observed,
	}}, nil)
}

func encodeTime(moment time.Time) (json.RawMessage, error) {
	return json.Marshal(map[string]string{"time": moment.Format(time.RFC3339)})
}

func (s *session) storeUpdate(ctx context.Context, delivered delivery) error {
	kind := store.Observed
	if delivered.isFirst {
		kind = store.FoundAfterGap
		if !s.recordedAreas[delivered.area] {
			kind = store.Initial
		}
	}
	changes := s.compare(delivered, kind)
	if len(changes) == 0 && delivered.update.Measurement == nil {
		return nil
	}
	if err := s.write(ctx, changes, delivered.update.Measurement); err != nil {
		return err
	}
	for _, change := range changes {
		key := subjectKey{change.Area, change.Subject}
		if change.After == nil {
			delete(s.known, key)
		} else {
			s.known[key] = change.After
		}
	}

	return nil
}

func (s *session) write(ctx context.Context, changes []store.Change, measurement *source.Measurement) error {
	uptime := s.clock.Uptime()
	if err := s.store.Add(ctx, s.id, s.clock.Now(), changes, measurement); err != nil {
		return err
	}
	s.lastSeen = uptime

	return nil
}

func (s *session) compare(delivered delivery, kind store.Kind) []store.Change {
	now := s.clock.Now()
	updated := map[subjectKey]json.RawMessage{}
	var changes []store.Change
	for _, observation := range s.addMissing(delivered) {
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

	return changes
}

func (s *session) addMissing(delivered delivery) []source.Observation {
	observations := slices.Clone(delivered.update.Observations)
	present := map[string]bool{}
	for _, observation := range observations {
		present[observation.Subject] = true
	}
	isMissing := func(key subjectKey) bool {
		return key.area == delivered.area && !present[key.subject] &&
			slices.ContainsFunc(delivered.update.Complete, func(prefix string) bool { return strings.HasPrefix(key.subject, prefix) })
	}
	known := slices.SortedFunc(maps.Keys(s.known), func(left subjectKey, right subjectKey) int {
		return strings.Compare(left.subject, right.subject)
	})
	for _, key := range known {
		if isMissing(key) {
			observations = append(observations, source.ObserveGone(key.area, key.subject))
		}
	}

	return observations
}
