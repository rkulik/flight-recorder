package mcpserver

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/rkulik/flight-recorder/internal/record"
	"github.com/rkulik/flight-recorder/internal/source"
	"github.com/rkulik/flight-recorder/internal/store"
)

const (
	listChangesDescription = `Lists what changed on this server in a period, in the order in which it happened. ` +
		`Start here to find out when a fault began and what happened around it. ` +
		`A change without "before" is something that appeared, one without "after" is something that is gone or a service that was stopped. ` +
		`Short successful runs of services are not listed. ` +
		`An entry of the type "gap" is a time in which nothing was recorded, so it does not mean that nothing happened; ` +
		`"found_after_gap" marks changes that happened somewhere in the gap before them. ` +
		`Use get_system_state for what the server looks like at one moment, and search_logs for why something happened.`

	noticeMore = "There are more entries. Call list_system_changes again with only this cursor to continue."

	shortestEntry = 50
	afterLast     = math.MaxInt64
)

type listChangesInput struct {
	From   string `json:"from,omitempty" jsonschema:"start of the period, RFC 3339 with an offset, such as 2026-01-31T17:45:00+01:00; required unless a cursor is given"`
	To     string `json:"to,omitempty" jsonschema:"end of the period, RFC 3339 with an offset; default: now"`
	Area   string `json:"area,omitempty" jsonschema:"only list changes of one area: network, services, system (starts of the server and clock jumps), resources or connectivity; default: all"`
	Cursor string `json:"cursor,omitempty" jsonschema:"next_cursor of the previous answer; everything else is taken from that request"`
}

type changeList struct {
	clockReading
	Entries    []entry `json:"entries"`
	Notice     string  `json:"notice,omitempty"`
	NextCursor string  `json:"next_cursor,omitempty"`
}

type entry struct {
	Type          string          `json:"type"`
	Time          string          `json:"time,omitempty"`
	Area          string          `json:"area,omitempty"`
	Subject       string          `json:"subject,omitempty"`
	Before        json.RawMessage `json:"before,omitempty"`
	After         json.RawMessage `json:"after,omitempty"`
	FoundAfterGap bool            `json:"found_after_gap,omitempty"`
	From          string          `json:"from,omitempty"`
	To            string          `json:"to,omitempty"`
	Reason        string          `json:"reason,omitempty"`

	position position
}

// position is the place of an entry in the list: a gap comes before the changes of the session that follows it.
type position struct {
	Change int64 `json:"change"`
	Gap    int64 `json:"gap"`
}

type changeRequest struct {
	From  int64    `json:"from"`
	To    int64    `json:"to"`
	Area  string   `json:"area,omitempty"`
	After position `json:"after"`
}

func (s *Server) addListChanges(server *mcp.Server) {
	mcp.AddTool(server, &mcp.Tool{
		Name:        "list_system_changes",
		Description: listChangesDescription,
		Annotations: readOnly(),
	}, func(ctx context.Context, _ *mcp.CallToolRequest, input listChangesInput) (*mcp.CallToolResult, any, error) {
		answer, err := s.listChanges(ctx, input)

		return nil, answer, err
	})
}

func (s *Server) listChanges(ctx context.Context, input listChangesInput) (*changeList, error) {
	now := s.Clock.Now()
	request, err := createChangeRequest(input, now)
	if err != nil {
		return nil, err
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
	from, to := time.UnixMilli(request.From), time.UnixMilli(request.To)
	changes, err := recording.ReadPeriod(ctx, store.Period{
		From: from, To: to, Area: source.Area(request.Area), After: request.After.Change, Limit: s.Settings.MaxAnswerLength/shortestEntry + 1,
	})
	if err != nil {
		return nil, err
	}
	entries := mergeEntries(changes, describeGaps(findGaps(sessions, now), from, to), request.After)

	return s.createPage(entries, request, now)
}

func createChangeRequest(input listChangesInput, now time.Time) (changeRequest, error) {
	if input.Cursor != "" {
		return decodeCursor(input.Cursor)
	}
	if input.From == "" {
		return changeRequest{}, errors.New("from is missing: name the start of the period")
	}
	from, to, err := parsePeriod(input.From, input.To, now)
	if err != nil {
		return changeRequest{}, err
	}

	if input.Area != "" && !slices.Contains(source.Areas, source.Area(input.Area)) {
		return changeRequest{}, fmt.Errorf("the area %q does not exist: use network, services, system, resources, connectivity, or none for all", input.Area)
	}

	return changeRequest{From: from.UnixMilli(), To: to.UnixMilli(), Area: input.Area}, nil
}

func (s *Server) createPage(entries []entry, request changeRequest, now time.Time) (*changeList, error) {
	page := &changeList{clockReading: readClock(now), Entries: []entry{}}
	length := 0
	for _, listed := range entries {
		encoded, err := json.Marshal(listed)
		if err != nil {
			return nil, err
		}
		length += len(encoded)
		if length > s.Settings.MaxAnswerLength && len(page.Entries) > 0 {
			request.After = page.Entries[len(page.Entries)-1].position
			page.Notice = noticeMore
			page.NextCursor, err = encodeCursor(request)

			return page, err
		}
		page.Entries = append(page.Entries, listed)
	}

	return page, nil
}

func encodeCursor(request changeRequest) (string, error) {
	encoded, err := json.Marshal(request)

	return base64.RawURLEncoding.EncodeToString(encoded), err
}

func decodeCursor(cursor string) (changeRequest, error) {
	invalid := errors.New("the cursor is invalid: use next_cursor of the previous answer unchanged, or start again without a cursor")
	decoded, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return changeRequest{}, invalid
	}
	var request changeRequest
	if err := json.Unmarshal(decoded, &request); err != nil {
		return changeRequest{}, invalid
	}

	return request, nil
}

func mergeEntries(changes []store.Change, gaps []entry, after position) []entry {
	entries := make([]entry, 0, len(changes)+len(gaps))
	last := after
	addGapsUntil := func(session int64) {
		for len(gaps) > 0 && gaps[0].position.Gap <= session {
			if gaps[0].position.Gap > after.Gap {
				last.Gap = gaps[0].position.Gap
				gaps[0].position = last
				entries = append(entries, gaps[0])
			}
			gaps = gaps[1:]
		}
	}
	for _, change := range changes {
		addGapsUntil(change.Session)
		last.Change = change.ID
		entries = append(entries, entry{
			Type: "change", Time: formatTime(change.Time), Area: string(change.Area), Subject: change.Subject,
			Before: change.Before, After: change.After, FoundAfterGap: change.Kind == store.FoundAfterGap,
			position: last,
		})
	}
	addGapsUntil(afterLast)

	return entries
}

type gap struct {
	from   time.Time // zero if nothing is known before the gap
	to     time.Time
	next   int64
	reason string
}

func findGaps(sessions []store.Session, now time.Time) []gap {
	first, last := sessions[0], sessions[len(sessions)-1]
	gaps := []gap{{to: first.Started, next: first.ID, reason: "there are no records from before this time"}}
	for index, session := range sessions[1:] {
		previous := sessions[index]
		if !session.Started.Before(previous.LastSeen) {
			gaps = append(gaps, gap{from: previous.LastSeen, to: session.Started, next: session.ID, reason: explainEnd(previous.End)})
		}
	}
	if !isRecording(last, now) {
		gaps = append(gaps, gap{from: last.LastSeen, to: now, next: afterLast, reason: explainEnd(last.End) + " and is not running"})
	}

	return gaps
}

func isRecording(last store.Session, now time.Time) bool {
	return last.End == store.Unexpected && now.Sub(last.LastSeen) <= record.SilenceLimit
}

func explainEnd(end store.End) string {
	switch end {
	case store.Stopped:
		return "the recorder was stopped"
	case store.ShutDown:
		return "the server was shut down"
	case store.EventsLost:
		return "changes were lost, for example because they came in faster than they could be recorded"
	case store.WriteFailed:
		return "the recording could not be written, for example because the disk was full"
	case store.ClockJumped:
		return "the clock was changed"
	case store.WasSuspended:
		return "the server or the recorder stood still"
	case store.Unexpected:
	}

	return "the recorder ended unexpectedly, for example by a power loss or a crash,"
}

func describeGaps(gaps []gap, from time.Time, to time.Time) []entry {
	var entries []entry
	for _, found := range gaps {
		if found.from.IsZero() {
			if !from.Before(found.to) {
				continue
			}
			found.from = from
		}
		if !found.from.Before(to) || found.to.Before(from) {
			continue
		}
		entries = append(entries, entry{
			Type: "gap", From: formatTime(found.from), To: formatTime(found.to), Reason: found.reason,
			position: position{Gap: found.next},
		})
	}

	return entries
}
