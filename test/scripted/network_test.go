package scripted

import (
	"strings"
	"testing"
)

const (
	ipv6Address      = "address 2001:db8::10/64 dev lan0"
	ipv6AddressValue = `{"address":"2001:db8::10/64","device":"lan0","scope":"universe"}`
	noOwnRoute       = "its own network 192.0.2.0/24 has no route"
	noDefaultRoute   = "no default route"
)

func (s *server) currentProblems() string {
	s.t.Helper()

	return ask[state](s, "get_system_state", nil).problemNames()
}

func TestIPv6ServerWithContainersNeedsNoIPv4DefaultRoute(t *testing.T) {
	t.Parallel()
	server := newServer(t)
	server.network.become(ipv6Address, ipv6AddressValue)
	server.network.become(ipv6Default, ipv6DefaultValue)
	server.network.become("address 198.51.100.1/24 dev docker0", `{"address":"198.51.100.1/24","device":"docker0","scope":"universe"}`)
	server.network.become("route 198.51.100.0/24 dev docker0 metric 0", `{"destination":"198.51.100.0/24","device":"docker0","metric":0}`)
	server.startRecorder()

	if problems := server.currentProblems(); problems != "" {
		t.Errorf("want no problem, got %q", problems)
	}

	server.network.change(ipv6Default, "")

	if problems := server.currentProblems(); !strings.Contains(problems, noDefaultRoute) {
		t.Errorf("want the missing default route, got %q", problems)
	}
}

func TestServerWithBothProtocolsNeedsAnIPv4DefaultRoute(t *testing.T) {
	t.Parallel()
	server := newServer(t)
	server.network.become(lanAddress, lanAddressValue)
	server.network.become(lanRoute, lanRouteValue)
	server.network.become(ipv6Address, ipv6AddressValue)
	server.network.become(ipv6Default, ipv6DefaultValue)
	server.startRecorder()

	if problems := server.currentProblems(); !strings.Contains(problems, noDefaultRoute) {
		t.Errorf("want the missing default route, got %q", problems)
	}
}

func TestLinkThatIsSwitchedOffNeedsNoRoute(t *testing.T) {
	t.Parallel()
	server := newConnectedServer(t)
	server.network.change("address 198.51.100.10/24 dev lan1", `{"address":"198.51.100.10/24","device":"lan1","scope":"universe"}`)
	server.network.change("link lan1", `{"up":false,"carrier":false,"mtu":1500}`)

	if problems := server.currentProblems(); problems != "" {
		t.Errorf("want no problem, got %q", problems)
	}

	server.network.change("link lan1", `{"up":true,"carrier":true,"mtu":1500}`)

	if problems := server.currentProblems(); !strings.Contains(problems, "198.51.100.0/24 has no route") {
		t.Errorf("want the missing route, got %q", problems)
	}
}

func TestRouteOfAnotherTableDoesNotHideTheLostOne(t *testing.T) {
	t.Parallel()
	server := newConnectedServer(t)
	server.network.change(lanRoute+" table 100", `{"destination":"192.0.2.0/24","device":"lan0","metric":0,"table":100}`)
	server.network.change(lanRoute, "")

	if problems := server.currentProblems(); !strings.Contains(problems, noOwnRoute) {
		t.Errorf("want the missing route, got %q", problems)
	}
}

func TestNetworkThatOnlyEverUsedAnotherTableIsNotAProblem(t *testing.T) {
	t.Parallel()
	server := newServer(t)
	server.network.become(lanAddress, lanAddressValue)
	server.network.become(defaultRoute, defaultValue)
	server.network.become(lanRoute+" table 100", `{"destination":"192.0.2.0/24","device":"lan0","metric":0,"table":100}`)
	server.startRecorder()

	if problems := server.currentProblems(); problems != "" {
		t.Errorf("want no problem, got %q", problems)
	}
}
