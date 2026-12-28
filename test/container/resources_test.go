//go:build container

package container

import (
	"errors"
	"fmt"
	"testing"
)

func TestMemoryAboveALoweredLimitIsOneChangeAndOneProblem(t *testing.T) {
	t.Parallel()
	server := startServer(t)
	session := server.connect()
	server.waitUntilRecording(session)
	from := server.now()

	server.run(`mkdir -p /etc/flight-recorder && printf '[limits]\nmemory_percent = 6\n' > /etc/flight-recorder/config.toml && systemctl restart flight-recorder`)

	eventually(t, func() error {
		state, err := call[systemState](session, "get_system_state", nil)
		if err != nil {
			return err
		}
		for _, listed := range state.Problems {
			if listed.Subject == "memory" {
				return nil
			}
		}

		return fmt.Errorf("want the memory as a problem, got %+v", state.Problems)
	})
	list, err := call[changeList](session, "list_system_changes", map[string]any{"from": from, "area": "resources"})
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, listed := range list.Changes {
		if listed.Subject == "memory" {
			count++
		}
	}
	if count != 1 {
		t.Errorf("want one change of the memory, got %+v", list.Changes)
	}
}

func TestUnknownSettingIsRefused(t *testing.T) {
	t.Parallel()
	server := startServer(t)
	server.run(`mkdir -p /etc/flight-recorder && echo 'retention = 5' > /etc/flight-recorder/config.toml`)
	server.run(`! output=$(flight-recorder mcp 2>&1 < /dev/null) && echo "$output" | grep --quiet 'unknown setting "retention"'`)
}

func TestRouterThatDisappearsIsAProblem(t *testing.T) {
	t.Parallel()
	server := startServer(t)
	session := server.connect()
	server.waitUntilRecording(session)
	from := server.now()
	eventually(t, func() error {
		state, err := call[systemState](session, "get_system_state", nil)
		if err != nil {
			return err
		}
		if len(state.Connectivity) != 2 || state.Connectivity[1].Value["status"] != "reachable" {
			return fmt.Errorf("want a reachable router, got %+v", state.Connectivity)
		}

		return nil
	})

	server.run(createLAN + " && ip route replace default via 192.0.2.1 dev lan0")
	server.run("systemctl restart flight-recorder")

	eventually(t, func() error {
		return errors.Join(
			findChange(session, from, "router", func(found change) bool {
				return found.Before["status"] == "reachable" && found.After["address"] == "192.0.2.1" && found.After["status"] != "reachable"
			}),
			findChange(session, from, "name lookup", func(found change) bool { return found.After["status"] == "failing" }),
		)
	})
}
