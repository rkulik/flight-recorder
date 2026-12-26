// This program writes a made-up recording of the outage that led to Flight Recorder.
// All addresses are reserved for documentation, and all names are invented.
package main

import (
	"bufio"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/rkulik/flight-recorder/internal/replay"
	"github.com/rkulik/flight-recorder/internal/source"
	"github.com/rkulik/flight-recorder/internal/store"
)

const (
	day     = "2026-03-10"
	zone    = "+01:00"
	now     = "19:30:00"
	measure = time.Minute

	settings = "log_services = [\"backup\", \"dhcpcd\", \"web\"]\n"
)

//go:embed logs.txt
var logs string

//go:embed timeline.txt
var timeline string

func main() {
	if len(os.Args) != 2 {
		log.Fatal("usage: replay <directory>")
	}
	if err := write(context.Background(), os.Args[1]); err != nil {
		log.Fatal(err)
	}
}

func write(ctx context.Context, directory string) error {
	if err := os.MkdirAll(directory, 0o755); err != nil {
		return err
	}
	export, err := exportLogs()
	if err != nil {
		return err
	}
	files := map[string]string{
		replay.SettingsFile: settings,
		replay.TimeFile:     day + "T" + now + zone + "\n",
		"logs.export":       export,
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(directory, name), []byte(content), 0o644); err != nil {
			return err
		}
	}
	path := filepath.Join(directory, replay.RecordingFile)
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	recording, err := store.Open(ctx, path)
	if err != nil {
		return err
	}

	return errors.Join(writeTimeline(ctx, recording), recording.Close())
}

type writer struct {
	recording *store.Store
	session   int64
	kind      store.Kind
	last      time.Time
	known     map[string]json.RawMessage
}

// writeTimeline reads lines such as "17:44:52 network route default ... = {...}", where an empty value means gone.
// "session" begins a new session, and the changes of the same second belong to its first comparison.
func writeTimeline(ctx context.Context, recording *store.Store) error {
	written := &writer{recording: recording, known: map[string]json.RawMessage{}}
	var begun time.Time
	lines := bufio.NewScanner(strings.NewReader(timeline))
	for lines.Scan() {
		if lines.Text() == "" {
			continue
		}
		clock, rest, _ := strings.Cut(lines.Text(), " ")
		moment, err := parseClock(clock)
		if err != nil {
			return err
		}
		if boot, isSession := strings.CutPrefix(rest, "session "); isSession {
			if err := written.begin(ctx, boot, moment); err != nil {
				return err
			}
			begun = moment

			continue
		}
		if err := written.live(ctx, moment); err != nil {
			return err
		}
		if rest == "power lost" {
			continue
		}
		if moment.After(begun) {
			written.kind = store.Observed
		}
		if err := written.change(ctx, moment, rest); err != nil {
			return err
		}
	}
	end, err := parseClock(now)
	if err != nil {
		return err
	}

	return errors.Join(lines.Err(), written.live(ctx, end))
}

func (w *writer) begin(ctx context.Context, boot string, moment time.Time) error {
	w.kind = store.FoundAfterGap
	if w.session == 0 {
		w.kind = store.Initial
	}
	w.last = moment
	var err error
	w.session, err = w.recording.BeginSession(ctx, boot, moment, store.Unexpected, nil)

	return err
}

// live adds the measurements up to a moment, which are also the signs of life.
func (w *writer) live(ctx context.Context, until time.Time) error {
	for ; !w.last.After(until); w.last = w.last.Add(measure) {
		minute := float64(w.last.Minute())
		processor, temperature := 3+minute/20, 47+minute/30
		measurement := &source.Measurement{
			ProcessorPercent: &processor, MemoryPercent: 41 + minute/40, DiskPercent: 63.2, TemperatureCelsius: &temperature,
		}
		if err := w.recording.Add(ctx, w.session, w.last, nil, measurement); err != nil {
			return err
		}
	}

	return nil
}

func (w *writer) change(ctx context.Context, moment time.Time, described string) error {
	area, rest, _ := strings.Cut(described, " ")
	subject, value, isComplete := strings.Cut(rest, " =")
	if !isComplete {
		return fmt.Errorf("the timeline has an incomplete line: %s", described)
	}
	var after json.RawMessage
	if value = strings.TrimSpace(value); value != "" {
		after = json.RawMessage(value)
	}
	key := area + subject
	before := w.known[key]
	w.known[key] = after

	return w.recording.Add(ctx, w.session, moment, []store.Change{{
		Time: moment, Area: source.Area(area), Subject: subject, Before: before, After: after, Kind: w.kind,
	}}, nil)
}

// exportLogs writes the format that systemd-journal-remote turns into a journal file.
func exportLogs() (string, error) {
	var export strings.Builder
	for index, line := range strings.Split(strings.TrimSpace(logs), "\n") {
		parts := strings.SplitN(line, " ", 3)
		if len(parts) != 3 {
			return "", fmt.Errorf("the logs have an incomplete line: %s", line)
		}
		moment, err := parseClock(parts[0])
		if err != nil {
			return "", err
		}
		fmt.Fprintf(&export, "__REALTIME_TIMESTAMP=%d\n__MONOTONIC_TIMESTAMP=%d\n_BOOT_ID=%032x\n", moment.UnixMicro(), index+1, 1)
		fmt.Fprintf(&export, "_TRANSPORT=stdout\n_HOSTNAME=server\n_SYSTEMD_UNIT=%s.service\nMESSAGE=%s\n\n", parts[1], parts[2])
	}

	return export.String(), nil
}

func parseClock(clock string) (time.Time, error) {
	return time.Parse(time.RFC3339, day+"T"+clock+zone)
}
