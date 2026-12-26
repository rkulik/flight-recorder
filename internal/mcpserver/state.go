package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/rkulik/flight-recorder/internal/source"
	"github.com/rkulik/flight-recorder/internal/source/network"
	"github.com/rkulik/flight-recorder/internal/store"
)

const getStateDescription = `Shows what this server looks like now or looked like at an earlier time, with the problems first. ` +
	`Use it to find out what is wrong at one moment, or call it for two times to compare a fault with what was normal before. ` +
	`Services that are not listed are stopped. ` +
	`"since" is when something took on its value, as far as it was recorded. ` +
	`Use list_system_changes instead if you do not know when a fault began, and search_logs for why something happened.`

type getStateInput struct {
	Time string `json:"time,omitempty" jsonschema:"the moment to look at, RFC 3339 with an offset, such as 2026-01-31T17:45:00+01:00; default: now"`
}

type systemState struct {
	clockReading
	Time     string      `json:"time"`
	Notice   string      `json:"notice,omitempty"`
	Problems []problem   `json:"problems"`
	Network  []stateItem `json:"network"`
	Services []stateItem `json:"services"`
	System   []stateItem `json:"system"`

	Resources    resourceState `json:"resources"`
	Connectivity []stateItem   `json:"connectivity"`
}

type resourceState struct {
	Measurement *measurement `json:"measurement,omitempty"`
	Limits      []stateItem  `json:"limits"`
}

type measurement struct {
	Time string `json:"time"`
	source.Measurement
}

type stateItem struct {
	Subject string          `json:"subject"`
	Value   json.RawMessage `json:"value"`
	Since   string          `json:"since"`
}

func (s *Server) addGetState(server *mcp.Server) {
	mcp.AddTool(server, &mcp.Tool{
		Name:        "get_system_state",
		Description: getStateDescription,
		Annotations: readOnly(),
	}, func(ctx context.Context, _ *mcp.CallToolRequest, input getStateInput) (*mcp.CallToolResult, any, error) {
		answer, err := s.getState(ctx, input)

		return nil, answer, err
	})
}

func (s *Server) getState(ctx context.Context, input getStateInput) (*systemState, error) {
	now := s.Clock.Now()
	moment := now
	if input.Time != "" {
		var err error
		if moment, err = parseTime("time", input.Time, now); err != nil {
			return nil, err
		}
	}
	recording, err := s.openRecording()
	if err != nil {
		return nil, err
	}
	defer func() { _ = recording.Close() }()
	sessions, err := readSessions(ctx, recording)
	if err != nil {
		return nil, err
	}
	session, err := findSession(sessions, moment, now)
	if err != nil {
		return nil, err
	}
	latest, err := recording.ReadStateAt(ctx, session.ID, moment)
	if err != nil {
		return nil, err
	}

	described, err := s.describeState(latest, moment, now)
	if err != nil {
		return nil, err
	}
	measured, measuredAt, err := recording.ReadMeasurement(ctx, session.ID, moment)
	if err != nil {
		return nil, err
	}
	if measured != nil {
		described.Resources.Measurement = &measurement{Time: formatTime(measuredAt), Measurement: *measured}
	}

	return described, nil
}

func findSession(sessions []store.Session, moment time.Time, now time.Time) (store.Session, error) {
	for _, session := range slices.Backward(sessions) {
		if !moment.Before(session.Started) && !moment.After(session.LastSeen) {
			return session, nil
		}
	}
	last := sessions[len(sessions)-1]
	if moment.After(last.LastSeen) && isRecording(last, now) {
		return last, nil
	}
	for _, found := range findGaps(sessions, now) {
		if moment.After(found.to) || moment.Before(found.from) {
			continue
		}
		if found.from.IsZero() {
			return store.Session{}, fmt.Errorf("nothing was recorded at that time: there are no records from before %s", formatTime(found.to))
		}

		return store.Session{}, fmt.Errorf(
			"nothing was recorded at that time, because %s. The gap lasts from %s to %s: ask for a time outside of it, such as its start",
			found.reason, formatTime(found.from), formatTime(found.to))
	}

	return store.Session{}, fmt.Errorf("nothing was recorded at that time")
}

func (s *Server) describeState(latest []store.Change, moment time.Time, now time.Time) (*systemState, error) {
	networkState, err := decodeNetwork(latest)
	if err != nil {
		return nil, err
	}
	problems := networkState.findProblems()
	failures, err := findItemProblems(latest)
	if err != nil {
		return nil, err
	}
	described := &systemState{
		clockReading: readClock(now),
		Time:         formatTime(moment),
	}
	budget := &budget{left: s.Settings.MaxAnswerLength}
	described.Problems = fit(budget, append(problems, failures...))
	described.System = fit(budget, listItems(latest, source.System, []string{store.BootSubject}))
	described.Resources.Limits = fit(budget, listItems(latest, source.Resources, []string{""}))
	described.Connectivity = fit(budget, listItems(latest, source.Connectivity, []string{""}))
	described.Network = fit(budget, listItems(latest, source.Network, []string{network.RoutePrefix, network.AddressPrefix, network.LinkPrefix}))
	described.Services = fit(budget, listItems(latest, source.Services, []string{""}))
	neighbours := fit(budget, listItems(latest, source.Network, []string{network.NeighbourPrefix}))
	described.Network = append(described.Network, neighbours...)
	if budget.leftOut > 0 {
		described.Notice = fmt.Sprintf("The answer would be too long, so %d entries were left out. "+
			"list_system_changes shows what changed in a period, including entries left out here.", budget.leftOut)
	}

	return described, nil
}

// listItems sorts by the given order of subject prefixes.
func listItems(latest []store.Change, area source.Area, order []string) []stateItem {
	items := []stateItem{}
	for _, prefix := range order {
		for _, change := range latest {
			if change.Area == area && change.After != nil && strings.HasPrefix(change.Subject, prefix) {
				items = append(items, stateItem{Subject: change.Subject, Value: change.After, Since: formatTime(change.Time)})
			}
		}
	}

	return items
}

// budget is what is left of the longest allowed answer.
type budget struct {
	left    int
	leftOut int
}

func fit[Item any](remaining *budget, items []Item) []Item {
	for index, item := range items {
		encoded, err := json.Marshal(item)
		if err != nil || len(encoded) > remaining.left {
			remaining.leftOut += len(items) - index

			return items[:index]
		}
		remaining.left -= len(encoded) + 1
	}

	return items
}
