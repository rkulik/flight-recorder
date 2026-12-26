package connectivity

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"sync"
	"time"

	"github.com/vishvananda/netlink"
	"golang.org/x/net/icmp"
	"golang.org/x/net/ipv4"
	"golang.org/x/net/ipv6"
	"golang.org/x/sys/unix"

	"github.com/rkulik/flight-recorder/internal/source/network"
)

const (
	pingAttempts   = 3
	pingTimeout    = time.Second
	connectTimeout = 4 * time.Second
	lookupAttempts = 2
	lookupTimeout  = 5 * time.Second
)

// Checker runs the checks for real.
type Checker struct {
	LookupName string
}

func (c *Checker) Check(ctx context.Context) (Checks, error) {
	router, err := findRouter()
	if err != nil {
		return Checks{}, err
	}
	var checks Checks
	var running sync.WaitGroup
	if router.IsValid() {
		checks.Router = router.String()
		running.Go(func() { checks.RouterAnswer = askRouter(ctx, router) })
	}
	running.Go(func() { checks.LookupWorks = c.lookUp(ctx) })
	running.Wait()

	return checks, nil
}

func findRouter() (netip.Addr, error) {
	for _, family := range []int{netlink.FAMILY_V4, netlink.FAMILY_V6} {
		routes, err := network.ReadList(func() ([]netlink.Route, error) { return netlink.RouteList(nil, family) })
		if err != nil {
			return netip.Addr{}, fmt.Errorf("find router: %w", err)
		}
		best := netlink.Route{Priority: -1}
		for _, route := range routes {
			if isDefault(route) && route.Gw != nil && (best.Priority < 0 || route.Priority < best.Priority) {
				best = route
			}
		}
		if address, isValid := netip.AddrFromSlice(best.Gw); isValid {
			return addZone(address.Unmap(), best.LinkIndex), nil
		}
	}

	return netip.Addr{}, nil
}

func isDefault(route netlink.Route) bool {
	if route.Dst == nil {
		return true
	}
	ones, _ := route.Dst.Mask.Size()

	return ones == 0
}

func addZone(address netip.Addr, linkIndex int) netip.Addr {
	if !address.IsLinkLocalUnicast() || address.Is4() {
		return address
	}
	link, err := netlink.LinkByIndex(linkIndex)
	if err != nil {
		return address
	}

	return address.WithZone(link.Attrs().Name)
}

func askRouter(ctx context.Context, router netip.Addr) Answer {
	for attempt := range pingAttempts {
		if ping(router, attempt) {
			return Answered
		}
	}

	return connectTo(ctx, router)
}

// connectTo helps where ping is not allowed or not answered: a refused connection is an answer, too.
func connectTo(ctx context.Context, router netip.Addr) Answer {
	dialer := net.Dialer{Timeout: connectTimeout}
	connection, err := dialer.DialContext(ctx, "tcp", net.JoinHostPort(router.String(), "53"))
	if err == nil {
		_ = connection.Close()

		return Answered
	}
	if errors.Is(err, unix.ECONNREFUSED) {
		return Answered
	}
	if errors.Is(err, unix.EHOSTUNREACH) || errors.Is(err, unix.ENETUNREACH) {
		return Unreachable
	}

	return Silent
}

func ping(router netip.Addr, sequence int) bool {
	protocolName, listen := "udp4", "0.0.0.0"
	var request, reply icmp.Type = ipv4.ICMPTypeEcho, ipv4.ICMPTypeEchoReply
	protocol := unix.IPPROTO_ICMP
	if router.Is6() {
		protocolName, listen, protocol = "udp6", "::", unix.IPPROTO_ICMPV6
		request, reply = ipv6.ICMPTypeEchoRequest, ipv6.ICMPTypeEchoReply
	}
	connection, err := icmp.ListenPacket(protocolName, listen)
	if err != nil {
		return false
	}
	defer func() { _ = connection.Close() }()
	message := icmp.Message{Type: request, Body: &icmp.Echo{Seq: sequence, Data: []byte("flight-recorder")}}
	encoded, err := message.Marshal(nil)
	if err != nil {
		return false
	}
	if err := connection.SetDeadline(time.Now().Add(pingTimeout)); err != nil {
		return false
	}
	if _, err := connection.WriteTo(encoded, &net.UDPAddr{IP: router.AsSlice(), Zone: router.Zone()}); err != nil {
		return false
	}
	buffer := make([]byte, 1500)
	for {
		// The kernel only hands over replies to this very socket.
		length, _, err := connection.ReadFrom(buffer)
		if err != nil {
			return false
		}
		answer, err := icmp.ParseMessage(protocol, buffer[:length])
		if err == nil && answer.Type == reply {
			return true
		}
	}
}

// lookUp counts the answer that a name does not exist as working, because the name server did answer.
func (c *Checker) lookUp(ctx context.Context) bool {
	for range lookupAttempts {
		attempt, cancel := context.WithTimeout(ctx, lookupTimeout)
		_, err := net.DefaultResolver.LookupHost(attempt, c.LookupName)
		cancel()
		var failure *net.DNSError
		if err == nil || errors.As(err, &failure) && failure.IsNotFound {
			return true
		}
	}

	return false
}
