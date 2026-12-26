package mcpserver

import (
	"encoding/json"
	"fmt"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/rkulik/flight-recorder/internal/source"
	"github.com/rkulik/flight-recorder/internal/source/network"
	"github.com/rkulik/flight-recorder/internal/source/services"
	"github.com/rkulik/flight-recorder/internal/store"
)

type problem struct {
	Problem string `json:"problem"`
	Area    string `json:"area"`
	Subject string `json:"subject,omitempty"`
	Since   string `json:"since,omitempty"`
}

func findFailedServices(latest []store.Change) ([]problem, error) {
	var problems []problem
	for _, change := range latest {
		if change.Area != source.Services || change.After == nil {
			continue
		}
		var service services.Service
		if err := json.Unmarshal(change.After, &service); err != nil {
			return nil, fmt.Errorf("decode %s: %w", change.Subject, err)
		}
		found := problem{Area: string(source.Services), Subject: change.Subject, Since: formatTime(change.Time)}
		switch service.State {
		case services.StateFailed:
			found.Problem = "the service failed: " + service.Result
		case services.StateRestarting:
			found.Problem = "the service failed and is about to be restarted: " + service.Result
		default:
			continue
		}
		problems = append(problems, found)
	}

	return problems, nil
}

type networkState struct {
	isRecorded bool
	routes     []network.Route
	goneRoutes []goneRoute
	addresses  []localAddress
}

type goneRoute struct {
	network.Route
	time time.Time
}

type localAddress struct {
	network.Address
	subject string
	prefix  netip.Prefix
}

func decodeNetwork(latest []store.Change) (networkState, error) {
	var state networkState
	for _, change := range latest {
		if change.Area != source.Network {
			continue
		}
		state.isRecorded = true
		var err error
		switch {
		case strings.HasPrefix(change.Subject, network.RoutePrefix):
			err = state.addRoute(change)
		case strings.HasPrefix(change.Subject, network.AddressPrefix) && change.After != nil:
			err = state.addAddress(change)
		}
		if err != nil {
			return networkState{}, fmt.Errorf("decode %s: %w", change.Subject, err)
		}
	}

	return state, nil
}

func (n *networkState) addRoute(change store.Change) error {
	var route network.Route
	if change.After == nil {
		if err := json.Unmarshal(change.Before, &route); err != nil {
			return err
		}
		n.goneRoutes = append(n.goneRoutes, goneRoute{Route: route, time: change.Time})

		return nil
	}
	if err := json.Unmarshal(change.After, &route); err != nil {
		return err
	}
	n.routes = append(n.routes, route)

	return nil
}

func (n *networkState) addAddress(change store.Change) error {
	var address network.Address
	if err := json.Unmarshal(change.After, &address); err != nil {
		return err
	}
	prefix, err := netip.ParsePrefix(address.Address)
	if err != nil {
		return err
	}
	if !prefix.Addr().IsLoopback() {
		n.addresses = append(n.addresses, localAddress{Address: address, subject: change.Subject, prefix: prefix})
	}

	return nil
}

func (n *networkState) findProblems() []problem {
	problems := []problem{}
	if !n.isRecorded {
		return problems
	}
	if !n.hasDefaultRoute() {
		problems = append(problems, problem{
			Problem: "there is no default route, so nothing outside the server's own networks can be reached",
			Area:    string(source.Network),
			Since:   n.findLoss(func(route network.Route) bool { return isDefaultRoute(route) }),
		})
	}
	for _, address := range n.addresses {
		if isRoutable := address.prefix.Addr().Is4() && !address.prefix.IsSingleIP(); !isRoutable {
			continue
		}
		destination := address.prefix.Masked().String()
		leadsThere := func(route network.Route) bool {
			return route.Destination == destination && route.Device == address.Device
		}
		if !slices.ContainsFunc(n.routes, leadsThere) {
			problems = append(problems, problem{
				Problem: fmt.Sprintf("the server has the address %s on %s, but its own network %s has no route, so devices there cannot reach the server",
					address.Address.Address, address.Device, destination),
				Area: string(source.Network), Subject: address.subject, Since: n.findLoss(leadsThere),
			})
		}
	}

	return problems
}

// hasDefaultRoute asks for IPv4 unless the server only uses IPv6.
func (n *networkState) hasDefaultRoute() bool {
	usesOnlyIPv6 := len(n.addresses) > 0 && !slices.ContainsFunc(n.addresses, func(address localAddress) bool { return address.prefix.Addr().Is4() })

	return slices.ContainsFunc(n.routes, func(route network.Route) bool {
		return route.Type == "" && (route.Destination == network.DefaultIPv4 || usesOnlyIPv6 && route.Destination == network.DefaultIPv6)
	})
}

func isDefaultRoute(route network.Route) bool {
	return route.Destination == network.DefaultIPv4 || route.Destination == network.DefaultIPv6
}

func (n *networkState) findLoss(matches func(network.Route) bool) string {
	var latest time.Time
	for _, gone := range n.goneRoutes {
		if matches(gone.Route) && gone.time.After(latest) {
			latest = gone.time
		}
	}
	if latest.IsZero() {
		return ""
	}

	return formatTime(latest)
}
