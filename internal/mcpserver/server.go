// Package mcpserver offers the recording to an agent as read-only MCP tools.
package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/rkulik/flight-recorder/internal/clock"
	"github.com/rkulik/flight-recorder/internal/config"
	"github.com/rkulik/flight-recorder/internal/journal"
	"github.com/rkulik/flight-recorder/internal/store"
)

var errNothingRecorded = errors.New("nothing has been recorded yet: the flight-recorder service has not run on this server")

type Server struct {
	DatabasePath string
	Version      string
	Settings     config.Config
	Clock        clock.Clock
	Journal      journal.Journal
}

func (s *Server) Run(ctx context.Context, transport mcp.Transport) error {
	server := mcp.NewServer(&mcp.Implementation{Name: "flight-recorder", Title: "Flight Recorder", Version: s.Version}, nil)
	s.addGetState(server)
	s.addListChanges(server)
	s.addSearchLogs(server)

	return server.Run(ctx, transport)
}

// openRecording opens the database for one call only, so that a recorder installed or repaired later is found.
func (s *Server) openRecording() (*store.Store, error) {
	if _, err := os.Stat(s.DatabasePath); errors.Is(err, os.ErrNotExist) {
		return nil, errNothingRecorded
	}

	return store.OpenReadOnly(s.DatabasePath)
}

func readSessions(ctx context.Context, recording *store.Store) ([]store.Session, error) {
	sessions, err := recording.ReadSessions(ctx)
	if err == nil && len(sessions) == 0 {
		return nil, errNothingRecorded
	}

	return sessions, err
}

// clockReading is part of every answer, so that the agent can place times like "around 17:45".
type clockReading struct {
	ServerTime string `json:"server_time"`
	TimeZone   string `json:"time_zone"`
}

func readClock(now time.Time) clockReading {
	name, _ := now.Local().Zone()

	return clockReading{ServerTime: formatTime(now), TimeZone: name}
}

func formatTime(moment time.Time) string {
	return moment.Local().Format("2006-01-02T15:04:05.000Z07:00")
}

func parsePeriod(from string, to string, now time.Time) (time.Time, time.Time, error) {
	start, err := parseTime("from", from, now)
	if err != nil {
		return time.Time{}, time.Time{}, err
	}
	end := now
	if to != "" {
		if end, err = parseTime("to", to, now); err != nil {
			return time.Time{}, time.Time{}, err
		}
	}
	if end.Before(start) {
		return time.Time{}, time.Time{}, errors.New("the period ends before it starts")
	}

	return start, end, nil
}

func parseTime(name string, value string, now time.Time) (time.Time, error) {
	parsed, err := time.Parse(time.RFC3339, value)
	if err != nil {
		return time.Time{}, fmt.Errorf("%s must be an RFC 3339 time with an offset, such as 2026-01-31T17:45:00+01:00, not %q", name, value)
	}
	if parsed.After(now) {
		return time.Time{}, fmt.Errorf("%s is in the future: the server's time is %s", name, formatTime(now))
	}

	return parsed, nil
}

// answerAsText keeps the library from sending every answer twice, as text and as structured content,
// which would take up twice the longest allowed answer.
func answerAsText[Input, Answer any](answer func(context.Context, Input) (Answer, error)) mcp.ToolHandlerFor[Input, any] {
	return func(ctx context.Context, _ *mcp.CallToolRequest, input Input) (*mcp.CallToolResult, any, error) {
		answered, err := answer(ctx, input)
		if err != nil {
			return nil, nil, err
		}
		encoded, err := json.Marshal(answered)
		if err != nil {
			return nil, nil, err
		}

		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: string(encoded)}}}, nil, nil
	}
}

func readOnly() *mcp.ToolAnnotations {
	isOpenWorld := false

	return &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true, OpenWorldHint: &isOpenWorld}
}
