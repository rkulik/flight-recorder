// Package mcpserver offers the recording to an agent as read-only MCP tools.
package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/rkulik/flight-recorder/internal/store"
)

type Server struct {
	DatabasePath string
	Version      string
}

func (s *Server) Run(ctx context.Context, transport mcp.Transport) error {
	server := mcp.NewServer(&mcp.Implementation{Name: "flight-recorder", Title: "Flight Recorder", Version: s.Version}, nil)
	s.addListChanges(server)

	return server.Run(ctx, transport)
}

// openRecording opens the database for one call only, so that a recorder installed or repaired later is found.
func (s *Server) openRecording() (*store.Store, error) {
	if _, err := os.Stat(s.DatabasePath); errors.Is(err, os.ErrNotExist) {
		return nil, errors.New("nothing has been recorded yet: the flight-recorder service has not run on this server")
	}

	return store.OpenReadOnly(s.DatabasePath)
}

func parseTime(name string, value string) (time.Time, error) {
	parsed, err := time.Parse(time.RFC3339, value)
	if err != nil {
		return time.Time{}, fmt.Errorf("%s must be an RFC 3339 time with an offset, such as 2026-01-31T17:45:00+01:00, not %q", name, value)
	}

	return parsed, nil
}

func readOnly() *mcp.ToolAnnotations {
	isOpenWorld := false

	return &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true, OpenWorldHint: &isOpenWorld}
}
