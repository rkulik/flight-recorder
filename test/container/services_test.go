//go:build container

package container

import (
	"errors"
	"fmt"
	"testing"
)

func TestServiceThatStartsRestartsFailsAndStops(t *testing.T) {
	t.Parallel()
	server := startServer(t)
	session := server.connect()
	server.waitUntilRecording(session)
	from := server.now()

	server.run(`printf '[Service]\nExecStart=/bin/sleep infinity\n' > /etc/systemd/system/web.service && systemctl daemon-reload`)
	server.run("systemctl start web && sleep 1.1 && systemctl restart web && sleep 1.1 && systemctl kill --signal KILL web")

	eventually(t, func() error {
		state, err := call[systemState](session, "get_system_state", nil)
		if err != nil {
			return err
		}
		isProblem := false
		for _, listed := range state.Problems {
			isProblem = isProblem || listed.Subject == "web.service"
		}
		if !isProblem {
			return fmt.Errorf("want the failed service as a problem, got %+v", state.Problems)
		}

		return errors.Join(
			findChange(session, from, "web.service", func(found change) bool {
				return found.Before == nil && found.After["state"] == "running"
			}),
			findChange(session, from, "web.service", func(found change) bool {
				return found.After["state"] == "failed" && found.After["result"] == "signal"
			}),
		)
	})
	starts := map[any]bool{}
	list, err := call[changeList](session, "list_system_changes", map[string]any{"from": from, "area": "services"})
	if err != nil {
		t.Fatal(err)
	}
	for _, listed := range list.Changes {
		if listed.Subject == "web.service" && listed.After["state"] == "running" {
			starts[listed.After["started"]] = true
		}
	}
	if len(starts) != 2 {
		t.Errorf("want the start and the restart, got %+v", list.Changes)
	}

	server.run("systemctl start web && sleep 0.5 && systemctl stop web")
	eventually(t, func() error {
		return findChange(session, from, "web.service", func(found change) bool {
			return found.Before["state"] == "running" && found.After == nil
		})
	})
}

func TestSlowStartIsRecordedAndAShortRunIsNot(t *testing.T) {
	t.Parallel()
	server := startServer(t)
	session := server.connect()
	server.waitUntilRecording(session)
	from := server.now()

	server.run("systemd-run --unit short --property Type=oneshot --no-block true")
	server.run("systemd-run --unit slow --property Type=oneshot --no-block sleep 60")

	eventually(t, func() error {
		return findChange(session, from, "slow.service", func(found change) bool { return found.After["state"] == "starting" })
	})
	if err := findChange(session, from, "short.service", func(change) bool { return true }); err == nil {
		t.Error("a short successful run must not be listed")
	}
}

func TestCleanShutdownIsRecognised(t *testing.T) {
	t.Parallel()
	server := startServer(t)
	session := server.connect()
	server.waitUntilRecording(session)
	from := server.now()

	server.restart()

	eventually(t, func() error { return findGap(server.connect(), from, "server was shut down") })
}

func TestShortTimerJobIsNotListedAndLongJobSurvivesARestartOfTheRecorder(t *testing.T) {
	t.Parallel()
	server := startServer(t)
	session := server.connect()
	server.waitUntilRecording(session)
	server.run("systemd-run --unit slow --property Type=oneshot --no-block sleep 120")
	from := server.now()
	server.run("systemd-run --quiet --unit tiny --on-active=0 --timer-property AccuracySec=1us --property Type=exec sleep 1")
	eventually(t, func() error {
		return findChange(session, from, "slow.service", func(found change) bool { return found.After["state"] == "starting" })
	})
	if err := findChange(session, from, "tiny.service", func(change) bool { return true }); err == nil {
		t.Error("a short successful job of a timer must not be listed")
	}

	restarted := server.now()
	server.run("systemctl restart flight-recorder")
	eventually(t, func() error { return findGap(session, restarted, "stopped") })
	server.run("sleep 7")
	if err := findChange(session, restarted, "slow.service", func(change) bool { return true }); err == nil {
		t.Error("the job is still running, so nothing about it has changed")
	}
}
