// Package network watches routes, addresses, links and neighbours through the kernel's netlink events.
package network

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/vishvananda/netlink"
	"golang.org/x/sys/unix"

	"github.com/rkulik/flight-recorder/internal/source"
)

const (
	receiveBufferSize = 1 << 20
	resyncDelay       = 250 * time.Millisecond
	// The kernel does not tell when it forgets a neighbour, so the ones that are still known are read regularly.
	refreshInterval = time.Hour
	readAttempts    = 5
)

var errEventsLost = errors.New("the kernel dropped network events")

type Source struct{}

func New() *Source {
	return &Source{}
}

func (*Source) Area() source.Area {
	return source.Network
}

func (*Source) Run(ctx context.Context, _ map[string]json.RawMessage, emit func(source.Update)) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	events, err := subscribe(ctx.Done())
	if err != nil {
		return err
	}
	defer func() { go events.drain() }()
	watcher := &watcher{linkNames: map[int]string{}, neighbours: map[string]string{}}
	existing, err := watcher.readAll()
	if err != nil {
		return err
	}
	emit(existing)

	// The kernel does not announce the IPv4 routes it drops together with a link or an address,
	// nor the ones replaced by another route, so those events are followed by a full read.
	var resync <-chan time.Time
	refresh := time.NewTicker(refreshInterval)
	defer refresh.Stop()
	for {
		var observations []source.Observation
		var err error
		var open, incomplete bool
		select {
		case <-ctx.Done():
			return nil
		case <-refresh.C:
			resync = time.After(0)

			continue
		case <-resync:
			resync = nil
			update, err := watcher.readAll()
			if err != nil {
				return err
			}
			emit(update)

			continue
		case event, ok := <-events.routes:
			open, incomplete = ok, event.NlFlags&unix.NLM_F_REPLACE != 0
			if ok {
				observations, err = watcher.convertRouteEvent(event)
			}
		case event, ok := <-events.addresses:
			open, incomplete = ok, true
			if ok {
				observations, err = watcher.convertAddressEvent(event)
			}
		case event, ok := <-events.links:
			open, incomplete = ok, true
			if ok {
				observations, err = watcher.convertLinkEvent(event)
			}
		case event, ok := <-events.neighbours:
			open = ok
			if ok {
				observations, err = watcher.convertNeighbourEvent(event)
			}
		}
		if ctx.Err() != nil {
			return nil
		}
		if !open {
			return errEventsLost
		}
		if err != nil {
			return err
		}
		if len(observations) > 0 {
			emit(source.Update{Observations: observations})
		}
		if incomplete && resync == nil {
			resync = time.After(resyncDelay)
		}
	}
}

type events struct {
	routes     chan netlink.RouteUpdate
	addresses  chan netlink.AddrUpdate
	links      chan netlink.LinkUpdate
	neighbours chan netlink.NeighUpdate
}

// drain lets the library's goroutines end: they may be waiting to deliver one last event.
func (e events) drain() {
	var draining sync.WaitGroup
	draining.Go(func() { discard(e.routes) })
	draining.Go(func() { discard(e.addresses) })
	draining.Go(func() { discard(e.links) })
	draining.Go(func() { discard(e.neighbours) })
	draining.Wait()
}

func discard[Event any](events <-chan Event) {
	for range events { //nolint:revive // the events are not needed any more
	}
}

// ReadList reads a list again if it changed while the kernel was handing it over.
func ReadList[Item any](read func() ([]Item, error)) ([]Item, error) {
	var items []Item
	var err error
	for range readAttempts {
		items, err = read()
		if !errors.Is(err, netlink.ErrDumpInterrupted) {
			break
		}
	}

	return items, err
}

func subscribe(done <-chan struct{}) (events, error) {
	subscribed := events{
		routes:     make(chan netlink.RouteUpdate),
		addresses:  make(chan netlink.AddrUpdate),
		links:      make(chan netlink.LinkUpdate),
		neighbours: make(chan netlink.NeighUpdate),
	}
	err := errors.Join(
		netlink.RouteSubscribeWithOptions(subscribed.routes, done, netlink.RouteSubscribeOptions{ReceiveBufferSize: receiveBufferSize}),
		netlink.AddrSubscribeWithOptions(subscribed.addresses, done, netlink.AddrSubscribeOptions{ReceiveBufferSize: receiveBufferSize}),
		netlink.LinkSubscribeWithOptions(subscribed.links, done, netlink.LinkSubscribeOptions{ReceiveBufferSize: receiveBufferSize}),
		netlink.NeighSubscribeWithOptions(subscribed.neighbours, done, netlink.NeighSubscribeOptions{ReceiveBufferSize: receiveBufferSize}),
	)
	if err != nil {
		return events{}, fmt.Errorf("subscribe to network events: %w", err)
	}

	return subscribed, nil
}
