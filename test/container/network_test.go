//go:build container

package container

import (
	"errors"
	"fmt"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const createLAN = "ip link add lan0 type dummy && ip addr add 192.0.2.10/24 dev lan0 && ip link set lan0 up"

func TestRouteThatDisappearsForTwoSecondsIsListedTwice(t *testing.T) {
	t.Parallel()
	server := startServer(t)
	session := server.connect()
	server.run(createLAN + " && ip route add 198.51.100.0/24 via 192.0.2.1")
	server.waitUntilRecording(session)
	from := server.now()

	server.run("ip route del 198.51.100.0/24 && sleep 2 && ip route add 198.51.100.0/24 via 192.0.2.1")

	eventually(t, func() error {
		list, err := call[changeList](session, "list_system_changes", map[string]any{"from": from})
		if err != nil {
			return err
		}
		if len(list.Changes) != 2 {
			return fmt.Errorf("want 2 changes, got %+v", list.Changes)
		}
		gone, back := list.Changes[0], list.Changes[1]
		if gone.Before["destination"] != "198.51.100.0/24" || gone.After != nil {
			return fmt.Errorf("want the route to be gone, got %+v", gone)
		}
		if back.Before != nil || back.After["gateway"] != "192.0.2.1" {
			return fmt.Errorf("want the route to be back, got %+v", back)
		}
		if seconds := back.Time.Sub(gone.Time).Seconds(); seconds < 1.9 || seconds > 3 {
			return fmt.Errorf("want about 2 seconds between the changes, got %v", seconds)
		}

		return nil
	})
}

func TestRoutesTheKernelDropsSilentlyAreListed(t *testing.T) {
	t.Parallel()
	server := startServer(t)
	session := server.connect()
	server.run(createLAN)
	server.waitUntilRecording(session)
	from := server.now()

	server.run("ip link set lan0 down")

	eventually(t, func() error {
		return findChange(session, from, "route 192.0.2.0/24 dev lan0 metric 0", func(found change) bool {
			return found.Before["source"] == "192.0.2.10" && found.After == nil
		})
	})
}

func TestAddressLinkAndNeighbourChangesShowBeforeAndAfter(t *testing.T) {
	t.Parallel()
	server := startServer(t)
	session := server.connect()
	server.run(createLAN + " && ip neigh add 192.0.2.1 lladdr 02:00:00:00:00:01 dev lan0")
	server.waitUntilRecording(session)
	from := server.now()

	server.run("ip addr add 192.0.2.99/24 dev lan0 && ip addr del 192.0.2.99/24 dev lan0")
	server.run("ip neigh replace 192.0.2.1 lladdr 02:00:00:00:00:02 dev lan0")
	server.run("ip link set lan0 mtu 1400")

	eventually(t, func() error {
		return errors.Join(
			findChange(session, from, "address 192.0.2.99/24 dev lan0", func(found change) bool {
				return found.Before == nil && found.After["address"] == "192.0.2.99/24"
			}),
			findChange(session, from, "address 192.0.2.99/24 dev lan0", func(found change) bool {
				return found.Before["address"] == "192.0.2.99/24" && found.After == nil
			}),
			findChange(session, from, "neighbour 192.0.2.1 dev lan0", func(found change) bool {
				return found.Before["hardware_address"] == "02:00:00:00:00:01" && found.After["hardware_address"] == "02:00:00:00:00:02"
			}),
			findChange(session, from, "link lan0", func(found change) bool {
				return found.Before["mtu"] == 1500.0 && found.After["mtu"] == 1400.0
			}),
		)
	})
}

func TestLinkThatLeavesABridgeIsNotGone(t *testing.T) {
	t.Parallel()
	server := startServer(t)
	session := server.connect()
	server.run(createLAN + " && ip link add bridge0 type bridge && ip link set lan0 master bridge0 && ip link set bridge0 up")
	server.waitUntilRecording(session)
	server.run("sleep 1")
	from := server.now()

	server.run("ip link set lan0 nomaster && sleep 1")

	if err := findChange(session, from, "link lan0", func(found change) bool { return found.After == nil }); err == nil {
		t.Error("the link still exists")
	}
}

func TestDevicesBehindARemovedLinkAreGone(t *testing.T) {
	t.Parallel()
	server := startServer(t)
	session := server.connect()
	server.waitUntilRecording(session)
	from := server.now()
	server.run(createLAN + " && ip neigh add 192.0.2.1 lladdr 02:00:00:00:00:01 dev lan0 && sleep 1 && ip link del lan0")

	eventually(t, func() error {
		return findChange(session, from, "neighbour 192.0.2.1 dev lan0", func(found change) bool { return found.After == nil })
	})
}

func findChange(session *mcp.ClientSession, from string, subject string, matches func(change) bool) error {
	list, err := call[changeList](session, "list_system_changes", map[string]any{"from": from})
	if err != nil {
		return err
	}
	for _, listed := range list.Changes {
		if listed.Subject == subject && matches(listed) {
			return nil
		}
	}

	return fmt.Errorf("no matching change of %q in %+v", subject, list.Changes)
}
