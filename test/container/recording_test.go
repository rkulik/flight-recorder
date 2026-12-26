//go:build container

package container

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestTimeWithoutTheRecorderIsAGap(t *testing.T) {
	t.Parallel()
	server := startServer(t)
	session := server.connect()
	server.run(createLAN)
	server.waitUntilRecording(session)
	from := server.now()

	server.run("systemctl stop flight-recorder && ip addr add 192.0.2.99/24 dev lan0 && sleep 3 && systemctl start flight-recorder")

	eventually(t, func() error {
		return errors.Join(
			findGap(session, from, "stopped"),
			findChange(session, from, "address 192.0.2.99/24 dev lan0", func(found change) bool { return found.FoundAfterGap }),
		)
	})
}

func TestRecordingResumesOnceTheDiskHasSpaceAgain(t *testing.T) {
	t.Parallel()
	server := startServer(t)
	session := server.connect()
	server.waitUntilRecording(session)
	server.run("systemctl stop flight-recorder && mount -t tmpfs -o size=1m tmpfs /var/lib/flight-recorder && systemctl start flight-recorder")
	server.waitUntilRecording(session)
	from := server.now()

	server.run("dd if=/dev/zero of=/var/lib/flight-recorder/filler bs=4k 2>/dev/null || true")
	server.run(createLAN)
	server.run("sleep 2 && truncate --size 0 /var/lib/flight-recorder/filler")

	eventually(t, func() error {
		return errors.Join(
			findGap(session, from, "could not be written"),
			findChange(session, from, "address 192.0.2.10/24 dev lan0", func(found change) bool { return found.FoundAfterGap }),
		)
	})
}

func findGap(session *mcp.ClientSession, from string, reason string) error {
	list, err := call[changeList](session, "list_system_changes", map[string]any{"from": from})
	if err != nil {
		return err
	}
	for _, listed := range list.Changes {
		if listed.Type == "gap" && strings.Contains(listed.Reason, reason) {
			return nil
		}
	}

	return fmt.Errorf("no gap because %q in %+v", reason, list.Changes)
}
