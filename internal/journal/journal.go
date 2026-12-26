// Package journal searches the system log through journalctl. It never keeps a copy.
package journal

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	// Kernel can be allowed and searched like a service.
	Kernel = "kernel"

	program       = "/usr/bin/journalctl"
	maxLineLength = 2000
)

var ErrNotReadable = errors.New("no logs can be read: the user this program runs as must be a member of the group systemd-journal")

type Line struct {
	Time    time.Time
	Service string
	Text    string
}

type Search struct {
	From     time.Time
	To       time.Time
	Services []string
	Text     string
}

// Journal reads the log of the system, or a journal file if one is given.
type Journal struct {
	File string
}

// Find passes matching lines on in order until there are no more or accept returns false.
// The text is compared after hiding secrets, so that a search cannot be used to guess them.
func (j *Journal) Find(ctx context.Context, search Search, accept func(Line) bool) error {
	arguments := []string{
		"--since=@" + strconv.FormatInt(search.From.Unix(), 10),
		"--until=@" + strconv.FormatInt(search.To.Unix()+1, 10),
	}
	text := strings.ToLower(search.Text)
	matches := matchServices(search.Services)
	secrets := newHider()

	return j.read(ctx, append(arguments, matches...), func(found entry) bool {
		line := found.describe()
		line.Text = secrets.hide(line.Service, line.Text)
		if line.Time.Before(search.From) || line.Time.After(search.To) || !strings.Contains(strings.ToLower(line.Text), text) {
			return true
		}
		line.Text = cut(line.Text)

		return accept(line)
	})
}

// FindStart returns the time of the oldest line that still exists.
func (j *Journal) FindStart(ctx context.Context) (time.Time, error) {
	var start time.Time
	err := j.read(ctx, nil, func(found entry) bool {
		start = found.describe().Time

		return false
	})
	if err == nil && start.IsZero() {
		return time.Time{}, ErrNotReadable
	}

	return start, err
}

// matchServices only uses fields that a program cannot set itself. The names come from the settings, not from the agent.
func matchServices(services []string) []string {
	var matches []string
	for _, service := range services {
		if len(matches) > 0 {
			matches = append(matches, "+")
		}
		if service == Kernel {
			matches = append(matches, "_TRANSPORT=kernel")
		} else {
			matches = append(matches, "_SYSTEMD_UNIT="+service, "+", "_PID=1", "UNIT="+service)
		}
	}

	return matches
}

func (j *Journal) read(ctx context.Context, arguments []string, accept func(entry) bool) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	fixed := []string{
		"--output=json", "--all", "--no-pager", "--quiet",
		"--output-fields=MESSAGE,UNIT,_PID,_SYSTEMD_UNIT,_TRANSPORT",
	}
	if j.File != "" {
		fixed = append(fixed, "--file="+j.File)
	} else {
		fixed = append(fixed, "--system")
	}
	command := exec.CommandContext(ctx, program, append(fixed, arguments...)...) //nolint:gosec // nothing in here comes from the agent but two numbers
	command.Env = []string{"LC_ALL=C.UTF-8"}
	var problems bytes.Buffer
	command.Stderr = &problems
	output, err := command.StdoutPipe()
	if err != nil {
		return fmt.Errorf("read logs: %w", err)
	}
	if err := command.Start(); err != nil {
		return fmt.Errorf("read logs: %w", err)
	}
	isComplete, err := decode(output, accept)
	if err != nil || !isComplete {
		cancel()
		_ = command.Wait()

		return err
	}
	if err := command.Wait(); err != nil {
		if strings.Contains(problems.String(), "insufficient permissions") {
			return ErrNotReadable
		}

		return fmt.Errorf("read logs: %w: %s", err, strings.TrimSpace(problems.String()))
	}

	return nil
}

func decode(output io.Reader, accept func(entry) bool) (bool, error) {
	decoder := json.NewDecoder(output)
	for {
		var found entry
		err := decoder.Decode(&found)
		if errors.Is(err, io.EOF) {
			return true, nil
		}
		if err != nil {
			return false, fmt.Errorf("read logs: %w", err)
		}
		if !accept(found) {
			return false, nil
		}
	}
}

type entry struct {
	Microseconds string `json:"__REALTIME_TIMESTAMP"`
	Message      field  `json:"MESSAGE"`
	Unit         field  `json:"UNIT"`
	ProcessID    field  `json:"_PID"`
	SystemdUnit  field  `json:"_SYSTEMD_UNIT"`
	Transport    field  `json:"_TRANSPORT"`
}

func (e entry) describe() Line {
	microseconds, _ := strconv.ParseInt(e.Microseconds, 10, 64)
	service := string(e.SystemdUnit)
	switch {
	case e.Transport == Kernel:
		service = Kernel
	case e.Unit != "" && e.ProcessID == "1": // any other program could set this field, too
		service = string(e.Unit)
	}

	return Line{Time: time.UnixMicro(microseconds), Service: service, Text: string(e.Message)}
}

// field is a text, a list of bytes if it is not valid text, or a list of either if the entry has it several times.
type field string

func (f *field) UnmarshalJSON(encoded []byte) error {
	var text string
	if json.Unmarshal(encoded, &text) == nil {
		*f = field(text)

		return nil
	}
	var numbers []uint16
	if json.Unmarshal(encoded, &numbers) == nil {
		content := make([]byte, 0, len(numbers))
		for _, number := range numbers {
			content = append(content, byte(number)) //nolint:gosec // journalctl writes bytes
		}
		*f = field(strings.ToValidUTF8(string(content), "�"))

		return nil
	}
	var parts []field
	if err := json.Unmarshal(encoded, &parts); err != nil {
		return err
	}
	texts := make([]string, 0, len(parts))
	for _, part := range parts {
		texts = append(texts, string(part))
	}
	*f = field(strings.Join(texts, "\n"))

	return nil
}

func cut(text string) string {
	if len(text) <= maxLineLength {
		return text
	}
	end := maxLineLength
	for !utf8.RuneStart(text[end]) {
		end--
	}

	return text[:end] + "… [the rest of this line was left out]"
}
