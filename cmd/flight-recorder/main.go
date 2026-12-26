// Flight Recorder keeps a record of what changes on a Linux server and lets an AI agent read it.
package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/rkulik/flight-recorder/internal/clock"
	"github.com/rkulik/flight-recorder/internal/config"
	"github.com/rkulik/flight-recorder/internal/mcpserver"
	"github.com/rkulik/flight-recorder/internal/record"
	"github.com/rkulik/flight-recorder/internal/replay"
	"github.com/rkulik/flight-recorder/internal/source"
	"github.com/rkulik/flight-recorder/internal/source/connectivity"
	"github.com/rkulik/flight-recorder/internal/source/network"
	"github.com/rkulik/flight-recorder/internal/source/resources"
	"github.com/rkulik/flight-recorder/internal/source/services"
	"github.com/rkulik/flight-recorder/internal/store"
)

const (
	databasePath = "/var/lib/flight-recorder/recording.db"
	settingsPath = "/etc/flight-recorder/config.toml"
)

var version = "development"

const usage = `usage: flight-recorder <command>

  record   record what changes on this server (started by systemd)
  mcp      let an agent read the recording over standard input and output
  version  print the version

  mcp --replay <directory>  answer from a prepared recording instead`

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(ctx context.Context, arguments []string) error {
	if len(arguments) == 3 && arguments[0] == "mcp" && arguments[1] == "--replay" {
		server, err := replay.Load(arguments[2], version)
		if err != nil {
			return err
		}

		return server.Run(ctx, &mcp.StdioTransport{})
	}
	if len(arguments) != 1 {
		return errors.New(usage)
	}
	switch arguments[0] {
	case "record":
		return runRecorder(ctx)
	case "mcp":
		settings, err := config.Load(settingsPath)
		if err != nil {
			return err
		}
		server := &mcpserver.Server{DatabasePath: databasePath, Version: version, Settings: settings, Clock: clock.System{}}

		return server.Run(ctx, &mcp.StdioTransport{})
	case "version":
		fmt.Println(version)

		return nil
	}

	return errors.New(usage)
}

func runRecorder(ctx context.Context) error {
	settings, err := config.Load(settingsPath)
	if err != nil {
		return err
	}
	bootID, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil {
		return fmt.Errorf("read boot id: %w", err)
	}
	recording, err := store.Open(ctx, databasePath)
	if err != nil {
		return err
	}
	defer func() { _ = recording.Close() }()
	checker := &connectivity.Checker{LookupName: settings.LookupName}
	recorder := &record.Recorder{
		Store: recording,
		Sources: []source.Source{
			network.New(),
			services.New(),
			resources.New(settings.Limits, time.Tick(record.Interval), (&resources.Reader{}).Read),
			connectivity.New(time.Tick(record.Interval), checker.Check),
		},
		BootID:    strings.TrimSpace(string(bootID)),
		BootTime:  time.Now().Add(-clock.System{}.Uptime()),
		Clock:     clock.System{},
		Ticks:     time.Tick(record.Interval),
		Retention: settings.Retention(),

		IsShuttingDown: services.IsShuttingDown,
	}

	return recorder.Run(ctx)
}
