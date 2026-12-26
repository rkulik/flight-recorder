// Package scripted runs the real recorder and the real tools with scripted observations and a scripted clock.
package scripted

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/rkulik/flight-recorder/internal/config"
	"github.com/rkulik/flight-recorder/internal/mcpserver"
	"github.com/rkulik/flight-recorder/internal/record"
	"github.com/rkulik/flight-recorder/internal/source"
	"github.com/rkulik/flight-recorder/internal/store"
)

type scriptedClock struct {
	mutex  sync.Mutex
	now    time.Time
	uptime time.Duration
}

func (c *scriptedClock) Now() time.Time {
	c.mutex.Lock()
	defer c.mutex.Unlock()

	return c.now
}

func (c *scriptedClock) Uptime() time.Duration {
	c.mutex.Lock()
	defer c.mutex.Unlock()

	return c.uptime
}

func (c *scriptedClock) Read() (time.Time, time.Duration) {
	c.mutex.Lock()
	defer c.mutex.Unlock()

	return c.now, c.uptime
}

func (c *scriptedClock) pass(duration time.Duration) {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	c.now = c.now.Add(duration)
	c.uptime += duration
}

func (c *scriptedClock) jump(duration time.Duration) {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	c.now = c.now.Add(duration)
}

type scriptedSource struct {
	area     source.Area
	mutex    sync.Mutex
	existing map[string]string
	fading   []string
	changes  chan scriptedChange
	failures chan error
	started  chan struct{}
}

type scriptedChange struct {
	update source.Update
	stored chan struct{}
}

func newScriptedSource(area source.Area) *scriptedSource {
	return &scriptedSource{
		area: area, existing: map[string]string{},
		changes: make(chan scriptedChange), failures: make(chan error), started: make(chan struct{}, 100),
	}
}

func (s *scriptedSource) Area() source.Area {
	return s.area
}

func (s *scriptedSource) Run(ctx context.Context, _ map[string]json.RawMessage, emit func(source.Update)) error {
	s.mutex.Lock()
	update := source.Update{Complete: []string{""}, Fading: s.fading}
	for subject, value := range s.existing {
		update.Observations = append(update.Observations, source.Observation{Area: s.area, Subject: subject, Value: json.RawMessage(value)})
	}
	s.mutex.Unlock()
	emit(update)
	if ctx.Err() == nil {
		s.started <- struct{}{}
	}
	for {
		select {
		case <-ctx.Done():
			return nil
		case err := <-s.failures:
			return err
		case change := <-s.changes:
			emit(change.update)
			close(change.stored)
		}
	}
}

// become changes the server without telling the recorder.
func (s *scriptedSource) become(subject string, value string) {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	if value == "" {
		delete(s.existing, subject)
	} else {
		s.existing[subject] = value
	}
}

// change changes the server and waits until the recorder has stored it.
func (s *scriptedSource) change(subject string, value string) {
	s.become(subject, value)
	observation := source.Observation{Area: s.area, Subject: subject}
	if value != "" {
		observation.Value = json.RawMessage(value)
	}
	s.send(source.Update{Observations: []source.Observation{observation}})
}

func (s *scriptedSource) send(update source.Update) {
	sent := scriptedChange{update: update, stored: make(chan struct{})}
	s.changes <- sent
	<-sent.stored
}

type server struct {
	t        *testing.T
	path     string
	clock    *scriptedClock
	network  *scriptedSource
	services *scriptedSource
	others   []source.Source
	settings config.Config
	bootID   string
	isDown   bool
	ticks    chan time.Time
	stop     func()
	tools    *mcp.ClientSession
}

func newServer(t *testing.T) *server {
	t.Helper()
	created := &server{
		t:        t,
		path:     filepath.Join(t.TempDir(), "recording.db"),
		clock:    &scriptedClock{now: at("17:00"), uptime: time.Hour},
		network:  newScriptedSource(source.Network),
		services: newScriptedSource(source.Services),
		settings: config.Default(),
		bootID:   "boot-1",
	}
	t.Cleanup(func() {
		if created.stop != nil {
			created.stop()
		}
	})

	return created
}

func at(clock string) time.Time {
	parsed, err := time.ParseInLocation("2006-01-02 15:04", "2026-03-10 "+clock, time.Local)
	if err != nil {
		panic(err)
	}

	return parsed
}

func (s *server) startRecorder() {
	s.t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	recording, err := store.Open(ctx, s.path)
	if err != nil {
		s.t.Fatal(err)
	}
	s.ticks = make(chan time.Time)
	recorder := &record.Recorder{
		Store:     recording,
		Sources:   append([]source.Source{s.network, s.services}, s.others...),
		BootID:    s.bootID,
		BootTime:  s.clock.Now(),
		Clock:     s.clock,
		Ticks:     s.ticks,
		Retention: s.settings.Retention(),

		IsShuttingDown: func(context.Context) bool { return s.isDown },
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := recorder.Run(ctx); err != nil {
			s.t.Error(err)
		}
	}()
	s.stop = func() {
		s.stop = nil
		cancel()
		<-done
		_ = recording.Close()
	}
	s.waitForSession()
}

func (s *server) waitForSession() {
	<-s.network.started
	<-s.services.started
}

// cutPower keeps what is on the disk and nothing else, as the recorder gets no chance to end its session.
func (s *server) cutPower() {
	s.t.Helper()
	content, err := os.ReadFile(s.path)
	if err != nil {
		s.t.Fatal(err)
	}
	copied := filepath.Join(s.t.TempDir(), "recording.db")
	if err := os.WriteFile(copied, content, 0o600); err != nil {
		s.t.Fatal(err)
	}
	s.stop()
	s.path, s.tools = copied, nil
}

func (s *server) pass(duration time.Duration) {
	for duration > 0 {
		step := min(duration, 2*record.Interval)
		s.clock.pass(step)
		duration -= step
		if s.stop != nil {
			s.tick()
		}
	}
}

// tick returns once the recorder is done with it, because only then it stores the empty update.
func (s *server) tick() {
	s.ticks <- s.clock.Now()
	s.network.send(source.Update{})
}

type answer struct {
	ServerTime string  `json:"server_time"`
	Entries    []entry `json:"entries"`
	NextCursor string  `json:"next_cursor"`
	Notice     string  `json:"notice"`
}

type entry struct {
	Type          string          `json:"type"`
	Time          string          `json:"time"`
	From          string          `json:"from"`
	To            string          `json:"to"`
	Reason        string          `json:"reason"`
	Subject       string          `json:"subject"`
	Before        json.RawMessage `json:"before"`
	After         json.RawMessage `json:"after"`
	FoundAfterGap bool            `json:"found_after_gap"`
}

func (e entry) String() string {
	if e.Type == "gap" {
		return "gap " + shorten(e.From) + "-" + shorten(e.To)
	}

	if e.Subject == "boot" {
		return shorten(e.Time) + " boot"
	}

	return shorten(e.Time) + " " + e.Subject + " " + string(e.Before) + "->" + string(e.After)
}

func shorten(value string) string {
	parsed, err := time.Parse(time.RFC3339, value)
	if err != nil {
		return value
	}

	return parsed.Local().Format("15:04")
}

func (s *server) list(arguments map[string]any) answer {
	s.t.Helper()

	return ask[answer](s, "list_system_changes", arguments)
}

func (s *server) listSince(clock string) answer {
	s.t.Helper()

	return s.list(map[string]any{"from": at(clock).Format(time.RFC3339)})
}

func (s *server) connect() *mcp.ClientSession {
	s.t.Helper()
	if s.tools != nil {
		return s.tools
	}
	clientEnd, serverEnd := mcp.NewInMemoryTransports()
	tools := &mcpserver.Server{DatabasePath: s.path, Version: "test", Settings: s.settings, Clock: s.clock}
	go func() { _ = tools.Run(s.t.Context(), serverEnd) }()
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0"}, nil)
	session, err := client.Connect(s.t.Context(), clientEnd, nil)
	if err != nil {
		s.t.Fatal(err)
	}
	s.tools = session

	return session
}

func call(s *server, tool string, arguments map[string]any) (string, error) {
	s.t.Helper()
	result, err := s.connect().CallTool(s.t.Context(), &mcp.CallToolParams{Name: tool, Arguments: arguments})
	if err != nil {
		return "", err
	}
	text := result.Content[0].(*mcp.TextContent).Text
	if result.IsError {
		return "", errors.New(text)
	}

	return text, nil
}

func ask[Answer any](s *server, tool string, arguments map[string]any) Answer {
	s.t.Helper()
	text, err := call(s, tool, arguments)
	if err != nil {
		s.t.Fatal(err)
	}
	var decoded Answer
	if err := json.Unmarshal([]byte(text), &decoded); err != nil {
		s.t.Fatal(err)
	}

	return decoded
}

func expectEntries(t *testing.T, got []entry, want ...string) {
	t.Helper()
	lines := make([]string, 0, len(got))
	for _, listed := range got {
		lines = append(lines, listed.String())
	}
	if strings.Join(lines, "\n") != strings.Join(want, "\n") {
		t.Fatalf("want\n%s\ngot\n%s", strings.Join(want, "\n"), strings.Join(lines, "\n"))
	}
}

func expectRefusal(t *testing.T, err error, reason string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), reason) {
		t.Fatalf("want a refusal containing %q, got %v", reason, err)
	}
}
