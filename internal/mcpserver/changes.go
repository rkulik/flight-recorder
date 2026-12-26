package mcpserver

import (
	"context"
	"encoding/json"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type listChangesInput struct {
	From string `json:"from" jsonschema:"start of the period, RFC 3339 with an offset"`
	To   string `json:"to,omitempty" jsonschema:"end of the period, RFC 3339 with an offset; default: now"`
}

type changeList struct {
	ServerTime string  `json:"server_time"`
	TimeZone   string  `json:"time_zone"`
	Entries    []entry `json:"entries"`
}

type entry struct {
	Type    string          `json:"type"`
	Time    string          `json:"time"`
	Area    string          `json:"area"`
	Subject string          `json:"subject"`
	Before  json.RawMessage `json:"before"`
	After   json.RawMessage `json:"after"`
}

func (s *Server) addListChanges(server *mcp.Server) {
	mcp.AddTool(server, &mcp.Tool{
		Name:        "list_system_changes",
		Description: "Lists what changed on this server in a period, in the order in which it happened.",
		Annotations: readOnly(),
	}, func(ctx context.Context, _ *mcp.CallToolRequest, input listChangesInput) (*mcp.CallToolResult, any, error) {
		answer, err := s.listChanges(ctx, input)

		return nil, answer, err
	})
}

func (s *Server) listChanges(ctx context.Context, input listChangesInput) (*changeList, error) {
	now := time.Now()
	from, err := parseTime("from", input.From)
	if err != nil {
		return nil, err
	}
	to := now
	if input.To != "" {
		if to, err = parseTime("to", input.To); err != nil {
			return nil, err
		}
	}
	recording, err := s.openRecording()
	if err != nil {
		return nil, err
	}
	defer func() { _ = recording.Close() }()
	changes, err := recording.ReadPeriod(ctx, from, to)
	if err != nil {
		return nil, err
	}
	list := &changeList{ServerTime: formatTime(now), TimeZone: now.Location().String(), Entries: []entry{}}
	for _, change := range changes {
		list.Entries = append(list.Entries, entry{
			Type: string(change.Kind), Time: formatTime(change.Time), Area: string(change.Area),
			Subject: change.Subject, Before: change.Before, After: change.After,
		})
	}

	return list, nil
}

func formatTime(moment time.Time) string {
	return moment.Local().Format("2006-01-02T15:04:05.000Z07:00")
}
