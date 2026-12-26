// Package replay lets the tools answer from a prepared recording, as if it were the time at which it ends.
package replay

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/rkulik/flight-recorder/internal/config"
	"github.com/rkulik/flight-recorder/internal/journal"
	"github.com/rkulik/flight-recorder/internal/mcpserver"
)

// The files a prepared recording consists of.
const (
	RecordingFile = "recording.db"
	JournalFile   = "logs.journal"
	SettingsFile  = "config.toml"
	TimeFile      = "now"
)

// Load prepares a server for the recording in a directory.
func Load(directory string, version string) (*mcpserver.Server, error) {
	settings, err := config.Load(filepath.Join(directory, SettingsFile))
	if err != nil {
		return nil, err
	}
	content, err := os.ReadFile(filepath.Join(directory, TimeFile)) //nolint:gosec // whoever starts the program chooses the directory
	if err != nil {
		return nil, fmt.Errorf("read time of the replay: %w", err)
	}
	now, err := time.Parse(time.RFC3339, strings.TrimSpace(string(content)))
	if err != nil {
		return nil, fmt.Errorf("read time of the replay: %w", err)
	}

	return &mcpserver.Server{
		DatabasePath: filepath.Join(directory, RecordingFile),
		Version:      version,
		Settings:     settings,
		Clock:        frozenClock{now: now},
		Journal:      journal.Journal{File: filepath.Join(directory, JournalFile)},
	}, nil
}

type frozenClock struct {
	now time.Time
}

func (f frozenClock) Now() time.Time {
	return f.now
}

func (frozenClock) Uptime() time.Duration {
	return 0
}

func (f frozenClock) Read() (time.Time, time.Duration) {
	return f.now, 0
}
