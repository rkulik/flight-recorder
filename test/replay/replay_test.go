//go:build container

package main

import (
	"context"
	"os/exec"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// An agent can only explain the outage if the tools give away both parts of the cause.
func TestReplayContainsTheCauseOfTheOutage(t *testing.T) {
	if output, err := exec.Command("make", "--directory", "../..", "replay").CombinedOutput(); err != nil {
		t.Fatalf("build replay: %v\n%s", err, output)
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0"}, nil)
	command := exec.Command("docker", "run", "--interactive", "--rm", "--network", "none", "flight-recorder-replay")
	session, err := client.Connect(context.Background(), &mcp.CommandTransport{Command: command}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = session.Close() }()
	around := map[string]any{"from": "2026-03-10T17:40:00+01:00", "to": "2026-03-10T17:50:00+01:00"}
	expectations := []struct {
		tool      string
		arguments map[string]any
		contained []string
	}{
		{"get_system_state", nil, []string{`"problems":[]`, `"previous_shutdown":"not clean"`}},
		{"get_system_state", map[string]any{"time": "2026-03-10T17:50:00+01:00"}, []string{"its own network 192.0.2.0/24 has no route", "no default route"}},
		{"list_system_changes", around, []string{"route 192.0.2.0/24 dev eth0", "02:00:5e:10:00:77"}},
		{"search_logs", around, []string{"02:00:5e:10:00:77 claims 192.0.2.10"}},
	}
	for _, expected := range expectations {
		result, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: expected.tool, Arguments: expected.arguments})
		if err != nil {
			t.Fatal(err)
		}
		text := result.Content[0].(*mcp.TextContent).Text
		for _, part := range expected.contained {
			if !strings.Contains(text, part) {
				t.Errorf("%s: want %q in %s", expected.tool, part, text)
			}
		}
	}
}
