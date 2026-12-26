package network

import (
	"fmt"
	"net"
	"net/netip"
	"strconv"

	"github.com/vishvananda/netlink"
	"golang.org/x/sys/unix"

	"github.com/rkulik/flight-recorder/internal/source"
)

const (
	RoutePrefix     = "route "
	AddressPrefix   = "address "
	LinkPrefix      = "link "
	NeighbourPrefix = "neighbour "

	DefaultIPv4 = "default"
	DefaultIPv6 = "default (IPv6)"
)

type Route struct {
	Destination string   `json:"destination"`
	Gateway     string   `json:"gateway,omitempty"`
	Device      string   `json:"device,omitempty"`
	Source      string   `json:"source,omitempty"`
	Metric      int      `json:"metric"`
	Table       int      `json:"table,omitempty"`
	Type        string   `json:"type,omitempty"`
	NextHops    []string `json:"next_hops,omitempty"`
}

type Address struct {
	Address   string `json:"address"`
	Device    string `json:"device"`
	Scope     string `json:"scope"`
	Duplicate bool   `json:"duplicate,omitempty"`
}

type Link struct {
	Up              bool   `json:"up"`
	Carrier         bool   `json:"carrier"`
	HardwareAddress string `json:"hardware_address,omitempty"`
	MTU             int    `json:"mtu"`
}

type Neighbour struct {
	Address         string `json:"address"`
	HardwareAddress string `json:"hardware_address"`
	Device          string `json:"device"`
}

type watcher struct {
	linkNames map[int]string
	// neighbours holds the device of every neighbour seen so far, by subject.
	neighbours map[string]string
}

func (w *watcher) readAll() (source.Update, error) {
	links, err := ReadList(netlink.LinkList)
	if err != nil {
		return source.Update{}, fmt.Errorf("read links: %w", err)
	}
	addresses, err := ReadList(func() ([]netlink.Addr, error) { return netlink.AddrList(nil, netlink.FAMILY_ALL) })
	if err != nil {
		return source.Update{}, fmt.Errorf("read addresses: %w", err)
	}
	everyTable := &netlink.Route{Table: unix.RT_TABLE_UNSPEC}
	routes, err := ReadList(func() ([]netlink.Route, error) {
		return netlink.RouteListFiltered(netlink.FAMILY_ALL, everyTable, netlink.RT_FILTER_TABLE)
	})
	if err != nil {
		return source.Update{}, fmt.Errorf("read routes: %w", err)
	}
	neighbours, err := ReadList(func() ([]netlink.Neigh, error) { return netlink.NeighList(0, netlink.FAMILY_ALL) })
	if err != nil {
		return source.Update{}, fmt.Errorf("read neighbours: %w", err)
	}

	// Neighbours are not complete: the kernel forgets idle ones, which says nothing about them.
	update := source.Update{Complete: []string{RoutePrefix, AddressPrefix, LinkPrefix}, Fading: []string{NeighbourPrefix}}
	collect := func(observations []source.Observation, err error) error {
		update.Observations = append(update.Observations, observations...)

		return err
	}
	present := map[string]bool{}
	for _, link := range links {
		present[link.Attrs().Name] = true
		w.linkNames[link.Attrs().Index] = link.Attrs().Name
		if err := collect(observe(LinkPrefix+link.Attrs().Name, describeLink(link.Attrs()))); err != nil {
			return source.Update{}, err
		}
	}
	for _, address := range addresses {
		if err := collect(w.observeAddress(*address.IPNet, address.LinkIndex, address.Scope, address.Flags)); err != nil {
			return source.Update{}, err
		}
	}
	for _, route := range routes {
		if err := collect(w.observeRoute(route)); err != nil {
			return source.Update{}, err
		}
	}
	for _, neighbour := range neighbours {
		if err := collect(w.observeNeighbour(neighbour)); err != nil {
			return source.Update{}, err
		}
	}
	for subject, device := range w.neighbours {
		if !present[device] {
			delete(w.neighbours, subject)
			update.Observations = append(update.Observations, source.ObserveGone(source.Network, subject))
		}
	}

	return update, nil
}

func (w *watcher) convertRouteEvent(event netlink.RouteUpdate) ([]source.Observation, error) {
	if event.Type == unix.RTM_DELROUTE && isRecorded(event.Route) {
		return []source.Observation{source.ObserveGone(source.Network, w.nameRoute(event.Route))}, nil
	}

	return w.observeRoute(event.Route)
}

func (w *watcher) convertAddressEvent(event netlink.AddrUpdate) ([]source.Observation, error) {
	if !event.NewAddr {
		return []source.Observation{source.ObserveGone(source.Network, w.nameAddress(event.LinkAddress, event.LinkIndex))}, nil
	}

	return w.observeAddress(event.LinkAddress, event.LinkIndex, event.Scope, event.Flags)
}

func (w *watcher) convertLinkEvent(event netlink.LinkUpdate) ([]source.Observation, error) {
	attributes := event.Attrs()
	if event.Family == unix.AF_BRIDGE {
		return nil, nil // the link has only joined or left a bridge
	}
	w.linkNames[attributes.Index] = attributes.Name
	if event.Header.Type == unix.RTM_DELLINK {
		return []source.Observation{source.ObserveGone(source.Network, LinkPrefix+attributes.Name)}, nil
	}

	if attributes.MTU == 0 {
		return nil, nil // a Wi-Fi event, such as a scan, that leaves out what has not changed
	}

	return observe(LinkPrefix+attributes.Name, describeLink(attributes))
}

func (w *watcher) convertNeighbourEvent(event netlink.NeighUpdate) ([]source.Observation, error) {
	if event.Type == unix.RTM_DELNEIGH {
		return nil, nil
	}

	return w.observeNeighbour(event.Neigh)
}

func (w *watcher) observeRoute(route netlink.Route) ([]source.Observation, error) {
	if !isRecorded(route) {
		return nil, nil
	}
	described := Route{
		Destination: nameDestination(route),
		Gateway:     formatIP(route.Gw),
		Device:      w.nameLink(route.LinkIndex),
		Source:      formatIP(route.Src),
		Metric:      route.Priority,
	}
	if via, isVia := route.Via.(*netlink.Via); isVia {
		described.Gateway = via.Addr.String()
	}
	if route.Table != unix.RT_TABLE_MAIN {
		described.Table = route.Table
	}
	if route.Type != unix.RTN_UNICAST {
		described.Type = nameRouteType(route.Type)
	}
	for _, hop := range route.MultiPath {
		described.NextHops = append(described.NextHops, formatIP(hop.Gw)+" dev "+w.nameLink(hop.LinkIndex))
	}

	return observe(w.nameRoute(route), described)
}

func (w *watcher) observeAddress(address net.IPNet, linkIndex int, scope int, flags int) ([]source.Observation, error) {
	return observe(w.nameAddress(address, linkIndex), Address{
		Address:   address.String(),
		Device:    w.nameLink(linkIndex),
		Scope:     netlink.Scope(scope).String(), //nolint:gosec // the kernel stores the scope in one byte
		Duplicate: flags&unix.IFA_F_DADFAILED != 0,
	})
}

func (w *watcher) observeNeighbour(neighbour netlink.Neigh) ([]source.Observation, error) {
	const unconfirmed = netlink.NUD_NOARP | netlink.NUD_INCOMPLETE | netlink.NUD_FAILED
	isDevice := neighbour.Family == netlink.FAMILY_V4 || neighbour.Family == netlink.FAMILY_V6
	if !isDevice || neighbour.State&unconfirmed != 0 || isZero(neighbour.HardwareAddr) {
		return nil, nil
	}
	device := w.nameLink(neighbour.LinkIndex)

	subject := NeighbourPrefix + neighbour.IP.String() + " dev " + device
	w.neighbours[subject] = device

	return observe(subject, Neighbour{
		Address:         neighbour.IP.String(),
		HardwareAddress: neighbour.HardwareAddr.String(),
		Device:          device,
	})
}

func (w *watcher) nameRoute(route netlink.Route) string {
	name := RoutePrefix + nameDestination(route)
	if route.Family == netlink.FAMILY_V6 && route.Gw != nil {
		// Several IPv6 routers may offer the same route, which are separate routes to the kernel.
		name += " via " + route.Gw.String()
	}
	if device := w.nameLink(route.LinkIndex); device != "" {
		name += " dev " + device
	}
	name += " metric " + strconv.Itoa(route.Priority)
	if route.Table != unix.RT_TABLE_MAIN {
		name += " table " + strconv.Itoa(route.Table)
	}
	if route.Tos != 0 {
		name += " tos " + strconv.Itoa(route.Tos)
	}

	return name
}

func (w *watcher) nameAddress(address net.IPNet, linkIndex int) string {
	return AddressPrefix + address.String() + " dev " + w.nameLink(linkIndex)
}

// nameLink keeps names of removed links, because events about their routes and addresses may follow.
func (w *watcher) nameLink(index int) string {
	if index == 0 {
		return ""
	}
	if name, isKnown := w.linkNames[index]; isKnown {
		return name
	}
	link, err := netlink.LinkByIndex(index)
	if err != nil {
		return "#" + strconv.Itoa(index)
	}
	w.linkNames[index] = link.Attrs().Name

	return link.Attrs().Name
}

func isRecorded(route netlink.Route) bool {
	if route.Table == unix.RT_TABLE_LOCAL || route.Flags&unix.RTM_F_CLONED != 0 {
		return false
	}

	return route.Type != unix.RTN_LOCAL && route.Type != unix.RTN_BROADCAST &&
		route.Type != unix.RTN_ANYCAST && route.Type != unix.RTN_MULTICAST
}

func nameDestination(route netlink.Route) string {
	isDefault := route.Dst == nil
	if !isDefault {
		ones, _ := route.Dst.Mask.Size()
		isDefault = ones == 0
	}
	if !isDefault {
		return route.Dst.String()
	}
	if route.Family == netlink.FAMILY_V6 {
		return DefaultIPv6
	}

	return DefaultIPv4
}

func nameRouteType(routeType int) string {
	switch routeType {
	case unix.RTN_BLACKHOLE:
		return "blackhole"
	case unix.RTN_UNREACHABLE:
		return "unreachable"
	case unix.RTN_PROHIBIT:
		return "prohibit"
	case unix.RTN_THROW:
		return "throw"
	}

	return strconv.Itoa(routeType)
}

func describeLink(attributes *netlink.LinkAttrs) Link {
	return Link{
		Up:              attributes.RawFlags&unix.IFF_UP != 0,
		Carrier:         attributes.RawFlags&unix.IFF_LOWER_UP != 0,
		HardwareAddress: attributes.HardwareAddr.String(),
		MTU:             attributes.MTU,
	}
}

func observe[Value any](subject string, value Value) ([]source.Observation, error) {
	observation, err := source.Observe(source.Network, subject, value)
	if err != nil {
		return nil, err
	}

	return []source.Observation{observation}, nil
}

func formatIP(ip net.IP) string {
	address, isValid := netip.AddrFromSlice(ip)
	if !isValid {
		return ""
	}

	return address.Unmap().String()
}

func isZero(address net.HardwareAddr) bool {
	for _, part := range address {
		if part != 0 {
			return false
		}
	}

	return true
}
