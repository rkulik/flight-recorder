package scripted

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/rkulik/flight-recorder/internal/source"
	"github.com/rkulik/flight-recorder/internal/source/connectivity"
	"github.com/rkulik/flight-recorder/internal/source/resources"
)

const (
	ipv6Default      = "route default (IPv6) via fe80::1 dev lan0 metric 1024"
	ipv6DefaultValue = `{"destination":"default (IPv6)","gateway":"fe80::1","device":"lan0","metric":1024}`
	linkLocal        = "address fe80::10/64 dev lan0"
	linkLocalValue   = `{"address":"fe80::10/64","device":"lan0","scope":"link"}`
)

func TestLosingEveryIPv4AddressIsAProblemDespiteIPv6(t *testing.T) {
	t.Parallel()
	server := newConnectedServer(t)
	server.network.change(ipv6Default, ipv6DefaultValue)
	server.network.change(linkLocal, linkLocalValue)
	server.network.change(lanAddress, "")
	server.network.change(lanRoute, "")
	server.network.change(defaultRoute, "")

	if problems := ask[state](server, "get_system_state", nil).problemNames(); !strings.Contains(problems, "no default route") {
		t.Errorf("want the missing default route, got %q", problems)
	}
}

func TestDefaultRouteOfAnotherTableDoesNotHideTheMissingOne(t *testing.T) {
	t.Parallel()
	server := newConnectedServer(t)
	server.network.change("route default dev wg0 metric 0 table 51820", `{"destination":"default","device":"wg0","metric":0,"table":51820}`)
	server.network.change(defaultRoute, "")

	if problems := ask[state](server, "get_system_state", nil).problemNames(); !strings.Contains(problems, "no default route") {
		t.Errorf("want the missing default route, got %q", problems)
	}
}

func TestServiceThatRestartsAfterSuccessIsNotAProblem(t *testing.T) {
	t.Parallel()
	server := newServer(t)
	server.services.become("poll.service", `{"state":"restarting","result":"success"}`)
	server.startRecorder()

	if problems := ask[state](server, "get_system_state", nil).problemNames(); problems != "" {
		t.Errorf("want no problem, got %q", problems)
	}
}

type brokenSource struct{}

func (brokenSource) Area() source.Area {
	return source.Connectivity
}

func (brokenSource) Run(context.Context, map[string]json.RawMessage, func(source.Update)) error {
	return errors.New("no connection")
}

func TestSourceThatCannotStartDoesNotStopTheOthers(t *testing.T) {
	t.Parallel()
	server := newServer(t)
	server.others = append(server.others, brokenSource{})
	server.startRecorder()
	eventuallyListed := func() bool {
		return strings.Contains(ask[state](server, "get_system_state", nil).problemNames(), "connectivity is not being recorded: no connection")
	}
	for deadline := time.Now().Add(5 * time.Second); !eventuallyListed(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("want the area that is not recorded as a problem")
		}
	}
	server.network.change(route, viaLAN)

	for _, listed := range server.listSince("17:00").Entries {
		if listed.Type == "gap" {
			t.Errorf("the other areas have no gap, got %v", listed)
		}
	}
}

func TestProblemsSurviveARestartOfTheRecorder(t *testing.T) {
	t.Parallel()
	server := newServer(t)
	answer, disk := connectivity.Answered, 95.0
	routerTicks, diskTicks := make(chan time.Time), make(chan time.Time)
	server.others = append(server.others,
		connectivity.New(routerTicks, func(context.Context) (connectivity.Checks, error) {
			return connectivity.Checks{Router: "192.0.2.1", RouterAnswer: answer, LookupWorks: true}, nil
		}),
		resources.New(server.settings.Limits, diskTicks, func() (resources.Reading, error) {
			return resources.Reading{MemoryPercent: 40, Disks: map[string]float64{"/": disk}}, nil
		}))
	tick := func() {
		for range 2 {
			routerTicks <- server.clock.Now()
			diskTicks <- server.clock.Now()
		}
	}
	server.startRecorder()
	tick()
	server.stop()
	answer, disk = connectivity.Silent, 87
	server.startRecorder()
	tick()

	problems := ask[state](server, "get_system_state", nil).problemNames()

	if problems != "the router 192.0.2.1 does not answer\ndisk / is above its limit of 90 %" {
		t.Errorf("want both problems, got %q", problems)
	}
}

func TestPowerLossIsAGapEvenIfTheClockIsBehindAfterwards(t *testing.T) {
	t.Parallel()
	server := newServer(t)
	server.startRecorder()
	server.pass(50 * time.Minute)
	server.cutPower()
	server.bootID = "boot-2"
	server.clock.jump(-33 * time.Minute)
	server.startRecorder()
	server.pass(time.Minute)

	for _, listed := range server.listSince("17:00").Entries {
		if listed.Type == "gap" && strings.Contains(listed.Reason, "power loss") && strings.Contains(listed.Reason, "clock was behind") {
			return
		}
	}
	t.Error("want a gap that says that its length is not known")
}

func TestDeletingOldRecordsDoesNotBringBackWhatIsGone(t *testing.T) {
	t.Parallel()
	server := newServer(t)
	server.services.become("backup.service", failed)
	server.startRecorder()
	server.stop()
	server.services.become("backup.service", "")
	server.clock.jump(-40 * 24 * time.Hour)
	server.startRecorder()
	server.clock.jump(40 * 24 * time.Hour)
	server.ticks <- server.clock.Now()
	server.waitForSession()
	server.pass(2 * time.Hour)

	if problems := ask[state](server, "get_system_state", nil).problemNames(); problems != "" {
		t.Errorf("want no problem, got %q", problems)
	}
}

func TestDevicesNotSeenForADayAreForgotten(t *testing.T) {
	t.Parallel()
	const phone, router = "neighbour 192.0.2.50 dev lan0", "neighbour 192.0.2.1 dev lan0"
	server := newServer(t)
	server.network.fading = []string{"neighbour "}
	server.network.become(phone, viaLAN)
	server.network.become(router, viaLAN)
	server.startRecorder()
	server.pass(13 * time.Hour)
	server.network.change(router, viaLAN)
	server.pass(13 * time.Hour)

	if current := ask[state](server, "get_system_state", nil); current.has(phone) || !current.has(router) {
		t.Errorf("want only the router, got %+v", current.Network)
	}
}
