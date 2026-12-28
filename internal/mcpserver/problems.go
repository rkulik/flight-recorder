package mcpserver

import (
	"encoding/json"
	"fmt"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/rkulik/flight-recorder/internal/source"
	"github.com/rkulik/flight-recorder/internal/source/connectivity"
	"github.com/rkulik/flight-recorder/internal/source/network"
	"github.com/rkulik/flight-recorder/internal/source/resources"
	"github.com/rkulik/flight-recorder/internal/source/services"
	"github.com/rkulik/flight-recorder/internal/store"
)

type problem struct {
	Problem string `json:"problem"`
	Area    string `json:"area"`
	Subject string `json:"subject,omitempty"`
	Since   string `json:"since,omitempty"`
}

// findItemProblems covers what can be told from a single value.
func findItemProblems(latest []store.Change) ([]problem, error) {
	explain := map[source.Area]func(string, json.RawMessage) (string, error){
		source.Services:     explainService,
		source.Resources:    explainLimit,
		source.Connectivity: explainConnectivity,
	}
	var problems []problem
	for _, change := range latest {
		explainArea, isExplained := explain[change.Area]
		if change.Subject == store.RecordingSubject {
			explainArea, isExplained = explainRecording(change.Area), true
		}
		if !isExplained || change.After == nil {
			continue
		}
		explanation, err := explainArea(change.Subject, change.After)
		if err != nil {
			return nil, fmt.Errorf("decode %s: %w", change.Subject, err)
		}
		if explanation != "" {
			problems = append(problems, problem{
				Problem: explanation, Area: string(change.Area), Subject: change.Subject, Since: formatTime(change.Time),
			})
		}
	}

	return problems, nil
}

func explainRecording(area source.Area) func(string, json.RawMessage) (string, error) {
	return func(_ string, value json.RawMessage) (string, error) {
		var status store.RecordingStatus
		err := json.Unmarshal(value, &status)

		return fmt.Sprintf("%s is not being recorded: %s", area, status.Reason), err
	}
}

func explainService(_ string, value json.RawMessage) (string, error) {
	var service services.Service
	if err := json.Unmarshal(value, &service); err != nil {
		return "", err
	}
	// Some services end successfully on purpose and are started again after a while.
	if service.Result == services.ResultSuccess {
		return "", nil
	}
	switch service.State {
	case services.StateFailed:
		return "the service failed: " + service.Result, nil
	case services.StateRestarting:
		return "the service failed and is about to be restarted: " + service.Result, nil
	}

	return "", nil
}

func explainLimit(subject string, value json.RawMessage) (string, error) {
	var limit resources.Limit
	if err := json.Unmarshal(value, &limit); err != nil || limit.Status != resources.StatusAboveLimit {
		return "", err
	}

	return fmt.Sprintf("%s is above its limit of %d %s", subject, limit.Limit, limit.Unit), nil
}

func explainConnectivity(_ string, value json.RawMessage) (string, error) {
	var status connectivity.Status
	if err := json.Unmarshal(value, &status); err != nil {
		return "", err
	}
	switch status.Status {
	case connectivity.StatusUnreachable:
		return fmt.Sprintf("the router %s does not answer", status.Address), nil
	case connectivity.StatusFailing:
		return "names cannot be looked up", nil
	}

	return "", nil
}

type networkState struct {
	isRecorded bool
	routes     []network.Route
	goneRoutes []goneRoute
	addresses  []localAddress
	linksDown  map[string]bool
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
	state := networkState{linksDown: map[string]bool{}}
	for _, change := range latest {
		if change.Area != source.Network || change.Subject == store.RecordingSubject {
			continue
		}
		state.isRecorded = true
		var err error
		switch {
		case strings.HasPrefix(change.Subject, network.RoutePrefix):
			err = state.addRoute(change)
		case strings.HasPrefix(change.Subject, network.AddressPrefix) && change.After != nil:
			err = state.addAddress(change)
		case strings.HasPrefix(change.Subject, network.LinkPrefix) && change.After != nil:
			err = state.addLink(change)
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

func (n *networkState) addLink(change store.Change) error {
	var link network.Link
	if err := json.Unmarshal(change.After, &link); err != nil {
		return err
	}
	n.linksDown[strings.TrimPrefix(change.Subject, network.LinkPrefix)] = !link.Up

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
			Since:   n.findLoss(isDefaultRoute),
		})
	}
	for _, address := range n.addresses {
		// A link that is switched off keeps its addresses but not its routes.
		if isRoutable := address.prefix.Addr().Is4() && !address.prefix.IsSingleIP() && !n.linksDown[address.Device]; !isRoutable {
			continue
		}
		destination := address.prefix.Masked().String()
		leadsThere := func(route network.Route) bool {
			return route.Destination == destination && route.Device == address.Device
		}
		if !n.hasRoute(leadsThere) {
			problems = append(problems, problem{
				Problem: fmt.Sprintf("the server has the address %s on %s, but its own network %s has no route, so devices there cannot reach the server",
					address.Address.Address, address.Device, destination),
				Area: string(source.Network), Subject: address.subject, Since: n.findLoss(leadsThere),
			})
		}
	}

	return problems
}

// hasRoute accepts a route of another table only if the main table never had one, as it is with a VRF:
// the other tables are used for some connections only.
func (n *networkState) hasRoute(matches func(network.Route) bool) bool {
	isInMainTable := func(route network.Route) bool { return route.Table == 0 && matches(route) }
	hasLostIt := slices.ContainsFunc(n.goneRoutes, func(gone goneRoute) bool { return isInMainTable(gone.Route) })

	return slices.ContainsFunc(n.routes, func(route network.Route) bool {
		return isInMainTable(route) || !hasLostIt && matches(route)
	})
}

// hasDefaultRoute asks for IPv4 unless the server only reaches others over IPv6.
// A server that has just lost its last IPv4 address still counts as using IPv4,
// but IPv4 addresses on other links, such as those of containers, do not.
func (n *networkState) hasDefaultRoute() bool {
	isIPv4 := func(route network.Route) bool {
		return isDefaultRoute(route) && route.Destination == network.DefaultIPv4
	}
	hasLostIPv4 := slices.ContainsFunc(n.goneRoutes, func(gone goneRoute) bool { return isIPv4(gone.Route) })
	hasIPv4Address := func(device string) bool {
		return slices.ContainsFunc(n.addresses, func(address localAddress) bool {
			return address.Device == device && address.prefix.Addr().Is4()
		})
	}
	usesIPv6 := slices.ContainsFunc(n.addresses, func(address localAddress) bool {
		return address.prefix.Addr().Is6() && !address.prefix.Addr().IsLinkLocalUnicast()
	})

	return slices.ContainsFunc(n.routes, func(route network.Route) bool {
		return isIPv4(route) || !hasLostIPv4 && usesIPv6 && isDefaultRoute(route) && !hasIPv4Address(route.Device)
	})
}

// isDefaultRoute only accepts the main table: the others are used for some connections only.
func isDefaultRoute(route network.Route) bool {
	return route.Table == 0 && route.Type == "" &&
		(route.Destination == network.DefaultIPv4 || route.Destination == network.DefaultIPv6)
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
