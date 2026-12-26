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
	seen          map[subjectKey]time.Duration
	fading        []subjectKey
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
	if err := s.storeChanges(ctx, s.findFaded(), nil); err != nil {
		return err
	}

	return s.store.DeleteBefore(ctx, s.clock.Now().Add(-retention))
}

type boot struct {
	Started          string `json:"started"`
	PreviousShutdown string `json:"previous_shutdown,omitempty"`
}

// describeStart returns nothing if an earlier session already recorded this start of the server.
func (s *session) describeStart(bootID string, started time.Time, earlier []store.Session) ([]store.Change, error) {
	described, kind := boot{Started: started.Format(time.RFC3339)}, store.Initial
	if len(earlier) > 0 {
		last := earlier[len(earlier)-1]
		if last.BootID == bootID {
			return nil, nil
		}
		described.PreviousShutdown, kind = describeShutdown(last.End), store.FoundAfterGap
	}
	encoded, err := json.Marshal(described)
	if err != nil {
		return nil, err
	}
	key := subjectKey{source.System, store.BootSubject}

	return []store.Change{{
		Time: s.started, Area: key.area, Subject: key.subject, Before: s.known[key], After: encoded, Kind: kind,
	}}, nil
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

// describeBeginning returns the changes that come with a new session: a start of the server and a jump of the clock.
func (s *session) describeBeginning(bootID string, bootTime time.Time, earlier []store.Session, jump *clockJump) ([]store.Change, error) {
	started, err := s.describeStart(bootID, bootTime, earlier)
	if err != nil || jump == nil {
		return started, err
	}
	before, err := encodeTime(jump.expected)
	if err != nil {
		return nil, err
	}
	after, err := encodeTime(jump.actual)
	if err != nil {
		return nil, err
	}

	return append(started, store.Change{
		Time: jump.actual, Area: source.System, Subject: store.ClockSubject, Before: before, After: after, Kind: store.Observed,
	}), nil
}

func encodeTime(moment time.Time) (json.RawMessage, error) {
	return json.Marshal(map[string]string{"time": moment.Format(time.RFC3339)})
}

func (s *session) storeUpdate(ctx context.Context, delivered delivery) error {
	kind := store.Observed
	if delivered.failure != nil {
		interrupted, err := source.Observe(delivered.area, store.RecordingSubject,
			store.RecordingStatus{Status: "interrupted", Reason: delivered.failure.Error()})
		if err != nil {
			return err
		}
		delivered.update.Observations = []source.Observation{interrupted}
	}
	if delivered.isFirst {
		kind = store.FoundAfterGap
		if !s.recordedAreas[delivered.area] {
			kind = store.Initial
		}
	}
	for _, prefix := range delivered.update.Fading {
		if fading := (subjectKey{delivered.area, prefix}); !slices.Contains(s.fading, fading) {
			s.fading = append(s.fading, fading)
		}
	}
	for _, observation := range delivered.update.Observations {
		s.seen[subjectKey{observation.Area, observation.Subject}] = s.clock.Uptime()
	}

	return s.storeChanges(ctx, s.compare(delivered, kind), delivered.update.Measurement)
}

func (s *session) storeChanges(ctx context.Context, changes []store.Change, measurement *source.Measurement) error {
	if len(changes) == 0 && measurement == nil {
		return nil
	}
	if err := s.write(ctx, changes, measurement); err != nil {
		return err
	}
	for _, change := range changes {
		key := subjectKey{change.Area, change.Subject}
		if change.After == nil {
			delete(s.known, key)
			delete(s.seen, key)
		} else {
			s.known[key] = change.After
		}
	}

	return nil
}

func (s *session) findFaded() []store.Change {
	var faded []store.Change
	for _, key := range s.sortKnown() {
		isFading := slices.ContainsFunc(s.fading, func(fading subjectKey) bool {
			return fading.area == key.area && strings.HasPrefix(key.subject, fading.subject)
		})
		if isFading && s.lastSeen-max(s.seen[key], s.startedUptime) >= fadeAfter {
			faded = append(faded, store.Change{
				Time: s.clock.Now(), Area: key.area, Subject: key.subject, Before: s.known[key], Kind: store.Observed,
			})
		}
	}

	return faded
}

func (s *session) listKnown(area source.Area) map[string]json.RawMessage {
	known := map[string]json.RawMessage{}
	for key, value := range s.known {
		if key.area == area {
			known[key.subject] = value
		}
	}

	return known
}

func (s *session) sortKnown() []subjectKey {
	return slices.SortedFunc(maps.Keys(s.known), func(left subjectKey, right subjectKey) int {
		return strings.Compare(left.subject, right.subject)
	})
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
	for _, key := range s.sortKnown() {
		hasResumed := delivered.isFirst && key == subjectKey{delivered.area, store.RecordingSubject}
		if hasResumed || isMissing(key) {
			observations = append(observations, source.ObserveGone(key.area, key.subject))
		}
	}

	return observations
}
