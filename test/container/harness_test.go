//go:build container

package container

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

var (
	image     = "flight-recorder-test:debian-" + debianVersion()
	baseImage = "flight-recorder-test-base:debian-" + debianVersion()
)

func TestMain(m *testing.M) {
	if err := buildImage(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}

	os.Exit(m.Run())
}

func buildImage() error {
	steps := []*exec.Cmd{
		exec.Command("go", "build", "-o", "flight-recorder", "../../cmd/flight-recorder"),
		exec.Command("cp", "../../packaging/flight-recorder.service", "."),
		exec.Command("docker", "build", "--quiet", "--build-arg", "DEBIAN="+debianVersion(), "--target", "base", "--tag", baseImage, "."),
		exec.Command("docker", "build", "--quiet", "--build-arg", "DEBIAN="+debianVersion(), "--tag", image, "."),
	}
	steps[0].Env = append(os.Environ(), "CGO_ENABLED=0")
	for _, step := range steps {
		if output, err := step.CombinedOutput(); err != nil {
			return fmt.Errorf("%s: %w\n%s", step, err, output)
		}
	}

	return nil
}

func debianVersion() string {
	if version := os.Getenv("DEBIAN_VERSION"); version != "" {
		return version
	}

	return "13"
}

type server struct {
	t  *testing.T
	id string
}

func startServer(t *testing.T) *server {
	t.Helper()

	return startServerFrom(t, image)
}

func startServerFrom(t *testing.T, tag string) *server {
	t.Helper()
	output, err := exec.Command("docker", "run", "--detach",
		"--cap-add", "NET_ADMIN", "--cap-add", "SYS_ADMIN",
		"--security-opt", "apparmor=unconfined", "--security-opt", "seccomp=unconfined",
		"--cgroupns", "private", "--tmpfs", "/run", "--tmpfs", "/run/lock",
		tag).Output()
	if err != nil {
		t.Fatalf("start container: %v", err)
	}
	started := &server{t: t, id: strings.TrimSpace(string(output))}
	t.Cleanup(func() {
		if t.Failed() {
			logs, _ := exec.Command("docker", "exec", started.id, "journalctl", "--no-pager", "--lines", "60").CombinedOutput()
			t.Logf("journal of the container:\n%s", logs)
		}
		_ = exec.Command("docker", "rm", "--force", started.id).Run()
	})

	return started
}

// restart shuts the server down properly and starts it again. The kernel, and with it the boot id, stays the same.
func (s *server) restart() {
	s.t.Helper()
	if output, err := exec.Command("docker", "restart", "--time", "30", s.id).CombinedOutput(); err != nil {
		s.t.Fatalf("restart container: %v\n%s", err, output)
	}
}

func (s *server) run(command string) string {
	s.t.Helper()
	output, err := exec.Command("docker", "exec", s.id, "sh", "-c", command).CombinedOutput()
	if err != nil {
		s.t.Fatalf("%s: %v\n%s", command, err, output)
	}

	return strings.TrimSpace(string(output))
}

func (s *server) now() string {
	s.t.Helper()

	return s.run("date --iso-8601=ns | tr , .")
}

func (s *server) connect() *mcp.ClientSession {
	s.t.Helper()

	return s.connectAs("agent")
}

func (s *server) connectAs(user string) *mcp.ClientSession {
	s.t.Helper()
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0"}, nil)
	command := exec.Command("docker", "exec", "--interactive", "--user", user, s.id, "flight-recorder", "mcp")
	command.Stderr = os.Stderr
	session, err := client.Connect(context.Background(), &mcp.CommandTransport{Command: command}, nil)
	if err != nil {
		s.t.Fatalf("connect: %v", err)
	}
	s.t.Cleanup(func() { _ = session.Close() })

	return session
}

type systemState struct {
	Problems []problem `json:"problems"`
	Network  []struct {
		Subject string `json:"subject"`
	} `json:"network"`
	Connectivity []struct {
		Subject string         `json:"subject"`
		Value   map[string]any `json:"value"`
	} `json:"connectivity"`
}

type problem struct {
	Problem string `json:"problem"`
	Area    string `json:"area"`
	Subject string `json:"subject"`
}

// networkProblems leaves out what depends on the computer the tests run on, such as its temperature.
func (s systemState) networkProblems() []problem {
	return slices.DeleteFunc(slices.Clone(s.Problems), func(listed problem) bool { return listed.Area != "network" })
}

type changeList struct {
	Changes []change `json:"entries"`
}

type change struct {
	Type    string         `json:"type"`
	Time    time.Time      `json:"time"`
	Area    string         `json:"area"`
	Subject string         `json:"subject"`
	Before  map[string]any `json:"before"`
	After   map[string]any `json:"after"`

	FoundAfterGap bool   `json:"found_after_gap"`
	Reason        string `json:"reason"`
}

// waitUntilRecording asks a tool rather than systemd: the unit counts as started before the first comparison is done.
func (s *server) waitUntilRecording(session *mcp.ClientSession) {
	s.t.Helper()
	eventually(s.t, func() error {
		state, err := call[systemState](session, "get_system_state", nil)
		if err == nil && len(state.Network) == 0 {
			return errors.New("the network has not been recorded yet")
		}

		return err
	})
}

func eventually(t *testing.T, check func() error) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for {
		err := check()
		if err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal(err)
		}
		time.Sleep(200 * time.Millisecond)
	}
}

func call[Answer any](session *mcp.ClientSession, tool string, arguments map[string]any) (Answer, error) {
	var answer Answer
	result, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: tool, Arguments: arguments})
	if err != nil {
		return answer, err
	}
	text := result.Content[0].(*mcp.TextContent).Text
	if result.IsError {
		return answer, fmt.Errorf("%s", text)
	}

	return answer, json.Unmarshal([]byte(text), &answer)
}
