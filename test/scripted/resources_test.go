package scripted

import (
	"context"
	"testing"
	"time"

	"github.com/rkulik/flight-recorder/internal/source/connectivity"
	"github.com/rkulik/flight-recorder/internal/source/resources"
)

type scriptedReadings struct {
	server  *server
	ticks   chan time.Time
	current resources.Reading
}

func newServerWithResources(t *testing.T, first resources.Reading) *scriptedReadings {
	t.Helper()
	server := newServer(t)
	readings := &scriptedReadings{server: server, ticks: make(chan time.Time), current: first}
	server.others = append(server.others, resources.New(server.settings.Limits, readings.ticks,
		func() (resources.Reading, error) { return readings.current, nil }))
	server.startRecorder()

	return readings
}

func (r *scriptedReadings) measure(next resources.Reading) {
	r.server.pass(time.Minute)
	r.current = next
	r.ticks <- r.server.clock.Now()
	r.ticks <- r.server.clock.Now()
}

func (r *scriptedReadings) measureTemperature(celsius float64) {
	r.measure(resources.Reading{MemoryPercent: 40, Disks: map[string]float64{"/": 50}, TemperatureCelsius: &celsius})
}

func TestValueAboveItsLimitIsListedOnceAndSoIsItsReturn(t *testing.T) {
	t.Parallel()
	cool := 60.0
	readings := newServerWithResources(t, resources.Reading{MemoryPercent: 40, Disks: map[string]float64{"/": 50}, TemperatureCelsius: &cool})
	for _, celsius := range []float64{70, 82, 79, 84, 76, 74, 79} {
		readings.measureTemperature(celsius)
	}

	listed := readings.server.listSince("17:00").Entries

	expectEntries(t, listed,
		`17:02 temperature {"status":"normal","limit":80,"unit":"°C"}->{"status":"above limit","limit":80,"unit":"°C"}`,
		`17:06 temperature {"status":"above limit","limit":80,"unit":"°C"}->{"status":"normal","limit":80,"unit":"°C"}`,
	)
	if problems := readings.server.stateAt("17:04").problemNames(); problems != "temperature is above its limit of 80 °C" {
		t.Errorf("want the temperature as a problem, got %q", problems)
	}
	if measured := readings.server.stateAt("17:04").Resources.Measurement["temperature_celsius"]; measured != 84.0 {
		t.Errorf("want the measurement of that time, got %v", measured)
	}
}

func TestServerWithoutTemperatureSensorHasNoProblem(t *testing.T) {
	t.Parallel()
	readings := newServerWithResources(t, resources.Reading{MemoryPercent: 40, Disks: map[string]float64{"/": 95}})
	readings.measure(readings.current)

	current := ask[state](readings.server, "get_system_state", nil)

	if current.problemNames() != "disk / is above its limit of 90 %" {
		t.Errorf("want only the full disk as a problem, got %q", current.problemNames())
	}
	if _, isMeasured := current.Resources.Measurement["temperature_celsius"]; isMeasured {
		t.Error("the temperature must be left out")
	}
}

func TestConnectivityProblemsBeginAndEnd(t *testing.T) {
	t.Parallel()
	server := newServer(t)
	checks := connectivity.Checks{Router: "192.0.2.1", RouterAnswer: connectivity.Answered, LookupWorks: true}
	ticks := make(chan time.Time)
	server.others = append(server.others, connectivity.New(ticks, func(context.Context) (connectivity.Checks, error) { return checks, nil }))
	server.startRecorder()
	check := func(router connectivity.Answer, lookupWorks bool) {
		server.pass(time.Minute)
		checks.RouterAnswer, checks.LookupWorks = router, lookupWorks
		ticks <- server.clock.Now()
		ticks <- server.clock.Now()
	}
	check(connectivity.Answered, true)
	check(connectivity.Silent, false)
	check(connectivity.Unreachable, false)
	check(connectivity.Answered, true)

	expectEntries(t, server.listSince("17:00").Entries,
		`17:02 router {"status":"reachable","address":"192.0.2.1"}->{"status":"unreachable","address":"192.0.2.1"}`,
		`17:02 name lookup {"status":"working"}->{"status":"failing"}`,
		`17:04 router {"status":"unreachable","address":"192.0.2.1"}->{"status":"reachable","address":"192.0.2.1"}`,
		`17:04 name lookup {"status":"failing"}->{"status":"working"}`,
	)
	if problems := server.stateAt("17:03").problemNames(); problems != "names cannot be looked up\nthe router 192.0.2.1 does not answer" {
		t.Errorf("want both problems, got %q", problems)
	}
}

func TestRouterThatNeverAnsweredIsNotAProblem(t *testing.T) {
	t.Parallel()
	server := newServer(t)
	ticks := make(chan time.Time)
	server.others = append(server.others, connectivity.New(ticks, func(context.Context) (connectivity.Checks, error) {
		return connectivity.Checks{Router: "192.0.2.1", RouterAnswer: connectivity.Silent, LookupWorks: true}, nil
	}))
	server.startRecorder()
	ticks <- server.clock.Now()
	ticks <- server.clock.Now()

	current := ask[state](server, "get_system_state", nil)

	if len(current.Problems) != 0 || len(current.Connectivity) != 2 {
		t.Fatalf("want no problem and two checks, got %+v", current)
	}
	if string(current.Connectivity[1].Value) != `{"status":"check unavailable","address":"192.0.2.1"}` {
		t.Errorf("want the check to be unavailable, got %s", current.Connectivity[1].Value)
	}
}
