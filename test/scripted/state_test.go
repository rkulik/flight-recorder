package scripted

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

const (
	lanRoute        = "route 192.0.2.0/24 dev lan0 metric 0"
	lanRouteValue   = `{"destination":"192.0.2.0/24","device":"lan0","source":"192.0.2.10","metric":0}`
	defaultRoute    = "route default dev lan0 metric 0"
	defaultValue    = `{"destination":"default","gateway":"192.0.2.1","device":"lan0","metric":0}`
	lanAddress      = "address 192.0.2.10/24 dev lan0"
	lanAddressValue = `{"address":"192.0.2.10/24","device":"lan0","scope":"universe"}`
)

type state struct {
	Time      string    `json:"time"`
	Problems  []problem `json:"problems"`
	Network   []item    `json:"network"`
	Services  []item    `json:"services"`
	Resources struct {
		Measurement map[string]any `json:"measurement"`
		Limits      []item         `json:"limits"`
	} `json:"resources"`
	Connectivity []item `json:"connectivity"`
	Notice       string `json:"notice"`
}

type problem struct {
	Problem string `json:"problem"`
	Subject string `json:"subject"`
	Since   string `json:"since"`
}

type item struct {
	Subject string          `json:"subject"`
	Value   json.RawMessage `json:"value"`
	Since   string          `json:"since"`
}

func (s *server) stateAt(clock string) state {
	s.t.Helper()

	return ask[state](s, "get_system_state", map[string]any{"time": at(clock).Format(time.RFC3339)})
}

func (s state) has(subject string) bool {
	for _, listed := range s.Network {
		if listed.Subject == subject {
			return true
		}
	}

	return false
}

func (s state) problemNames() string {
	names := make([]string, 0, len(s.Problems))
	for _, listed := range s.Problems {
		names = append(names, listed.Problem)
	}

	return strings.Join(names, "\n")
}

func newConnectedServer(t *testing.T) *server {
	t.Helper()
	server := newServer(t)
	server.network.become(lanAddress, lanAddressValue)
	server.network.become(lanRoute, lanRouteValue)
	server.network.become(defaultRoute, defaultValue)
	server.startRecorder()

	return server
}

func TestStateBeforeAndAfterARouteDisappeared(t *testing.T) {
	t.Parallel()
	server := newConnectedServer(t)
	server.pass(45 * time.Minute)
	server.network.change(defaultRoute, "")
	server.network.change(lanRoute, "")
	server.pass(15 * time.Minute)

	before, after, current := server.stateAt("17:40"), server.stateAt("17:50"), ask[state](server, "get_system_state", nil)

	if !before.has(lanRoute) || len(before.Problems) != 0 {
		t.Errorf("want the route and no problems at 17:40, got %+v", before)
	}
	for _, later := range []state{after, current} {
		if later.has(lanRoute) || !later.has(lanAddress) {
			t.Errorf("want the address without the route, got %+v", later)
		}
		problems := later.problemNames()
		if !strings.Contains(problems, "no default route") || !strings.Contains(problems, "own network 192.0.2.0/24 has no route") {
			t.Errorf("want both missing routes as problems, got %q", problems)
		}
	}
	if shorten(current.Time) != "18:00" {
		t.Errorf("want the current time, got %s", current.Time)
	}
}

func TestProblemsComeFirst(t *testing.T) {
	t.Parallel()
	server := newConnectedServer(t)
	server.network.change(defaultRoute, "")

	text, err := call(server, "get_system_state", nil)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Index(text, `"problems"`) > strings.Index(text, `"network"`) {
		t.Errorf("want the problems before everything else: %s", text)
	}
}

func TestStateAtATimeWithoutRecordIsRefused(t *testing.T) {
	t.Parallel()
	server := newConnectedServer(t)
	server.pass(10 * time.Minute)
	server.stop()
	server.pass(10 * time.Minute)
	server.startRecorder()
	server.pass(10 * time.Minute)
	server.stop()
	server.pass(10 * time.Minute)

	refusals := map[string]map[string]any{
		"nothing was recorded at that time":       {"time": at("17:15").Format(time.RFC3339)},
		"no records from before":                  {"time": at("16:00").Format(time.RFC3339)},
		"is not running":                          {},
		"in the future":                           {"time": at("20:00").Format(time.RFC3339)},
		"time must be an RFC 3339 time with an o": {"time": "yesterday"},
	}
	for reason, arguments := range refusals {
		_, err := call(server, "get_system_state", arguments)
		expectRefusal(t, err, reason)
	}
}

func TestStateSaysWhenSomethingWasLeftOut(t *testing.T) {
	t.Parallel()
	server := newServer(t)
	server.settings.MaxAnswerLength = 2000
	for index := range 60 {
		server.network.become(fmt.Sprintf("neighbour 192.0.2.%d dev lan0", index), viaLAN)
	}
	server.network.become(lanAddress, lanAddressValue)
	server.startRecorder()

	text, err := call(server, "get_system_state", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(text) > 2500 || !strings.Contains(text, "left out") || !strings.Contains(text, lanAddress) {
		t.Errorf("want a short answer with the address that says that something was left out, got %d characters: %s", len(text), text)
	}
}
