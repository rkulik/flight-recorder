package scripted

import (
	"errors"
	"fmt"
	"testing"
	"time"
)

const (
	route   = "route 192.0.2.0/24 dev lan0 metric 100"
	viaLAN  = `{"device":"lan0"}`
	viaWLAN = `{"device":"wlan0"}`
)

func TestChangesFromBeforeARestartAreStillListed(t *testing.T) {
	t.Parallel()
	server := newServer(t)
	server.network.become(route, viaLAN)
	server.startRecorder()
	server.pass(5 * time.Minute)
	server.network.change(route, "")
	server.pass(5 * time.Minute)
	server.stop()
	server.bootID = "boot-2"
	server.pass(10 * time.Minute)
	server.network.become(route, viaWLAN)
	server.startRecorder()
	server.pass(5 * time.Minute)

	listed := server.listSince("17:00").Entries

	expectEntries(t, listed,
		"17:05 "+route+" "+viaLAN+"->",
		"gap 17:10-17:20",
		"17:20 boot",
		"17:20 "+route+" ->"+viaWLAN,
	)
	if listed[0].FoundAfterGap || !listed[3].FoundAfterGap {
		t.Errorf("only the last change was found after a gap: %+v", listed)
	}
	if listed[1].Reason != "the recorder was stopped" {
		t.Errorf("unexpected reason: %q", listed[1].Reason)
	}
}

func TestPowerLossLeavesAGapFromTheLastSignOfLife(t *testing.T) {
	t.Parallel()
	server := newServer(t)
	server.startRecorder()
	server.pass(5 * time.Minute)
	server.cutPower()
	server.pass(time.Hour)
	server.startRecorder()

	listed := server.listSince("17:00").Entries

	expectEntries(t, listed, "gap 17:05-18:05")
}

func TestTimeWithoutRecordingAtBothEndsOfThePeriodIsAGap(t *testing.T) {
	t.Parallel()
	server := newServer(t)
	server.startRecorder()
	server.pass(5 * time.Minute)
	server.stop()
	server.pass(5 * time.Minute)

	expectEntries(t, server.listSince("16:30").Entries, "gap 16:30-17:00", "gap 17:05-17:10")
}

func TestLostEventsAreAGap(t *testing.T) {
	t.Parallel()
	server := newServer(t)
	server.network.become(route, viaLAN)
	server.startRecorder()
	server.pass(5 * time.Minute)
	server.clock.pass(20 * time.Second)
	server.network.become(route, viaWLAN)
	server.network.failures <- errors.New("lost")
	server.waitForSession()

	listed := server.listSince("17:00").Entries

	expectEntries(t, listed, "gap 17:05-17:05", "17:05 "+route+" "+viaLAN+"->"+viaWLAN)
	if !listed[1].FoundAfterGap {
		t.Error("the change was found after a gap")
	}
}

func TestClockJumpIsAChangeAndKeepsTheOrder(t *testing.T) {
	t.Parallel()
	server := newServer(t)
	server.startRecorder()
	server.network.change(route, viaLAN)
	server.pass(time.Minute)
	server.clock.jump(-30 * time.Minute)
	server.ticks <- server.clock.Now()
	server.waitForSession()
	server.network.change(route, viaWLAN)
	server.pass(40 * time.Minute)

	listed := server.listSince("16:30").Entries

	if len(listed) != 4 {
		t.Fatalf("want 4 entries, got %v", listed)
	}
	jump := listed[2]
	if jump.Subject != "clock" || shorten(jump.Time) != "16:31" {
		t.Errorf("want the jump third, got %v", jump)
	}
	expectEntries(t, []entry{listed[0], listed[1], listed[3]},
		"gap 16:30-17:00",
		"17:00 "+route+" ->"+viaLAN,
		"16:31 "+route+" "+viaLAN+"->"+viaWLAN,
	)
}

func TestLongListsContinueWithACursor(t *testing.T) {
	t.Parallel()
	server := newServer(t)
	server.settings.MaxAnswerLength = 2000
	server.startRecorder()
	for index := range 40 {
		server.network.change(fmt.Sprintf("neighbour 192.0.2.%d dev lan0", index), viaLAN)
	}
	first := server.listSince("17:00")
	if first.NextCursor == "" || first.Notice == "" {
		t.Fatalf("want a cursor and a notice, got %+v", first)
	}
	server.stop()
	server.pass(5 * time.Minute)
	server.startRecorder()

	seen := first.Entries
	for cursor := first.NextCursor; cursor != ""; {
		page := server.list(map[string]any{"cursor": cursor})
		seen = append(seen, page.Entries...)
		cursor = page.NextCursor
	}

	if len(seen) != 40 {
		t.Fatalf("want 40 changes, got %d", len(seen))
	}
	for index, listed := range seen {
		if want := fmt.Sprintf("neighbour 192.0.2.%d dev lan0", index); listed.Subject != want {
			t.Fatalf("want %s at %d, got %s", want, index, listed.Subject)
		}
	}
}

func TestOldRecordsAreDeletedAfterTheSetAge(t *testing.T) {
	t.Parallel()
	server := newServer(t)
	server.settings.RetentionDays = 1
	server.startRecorder()
	server.network.change(route, viaLAN)
	server.pass(26 * time.Hour)
	server.network.change(route, viaWLAN)

	listed := server.listSince("16:00").Entries

	if len(listed) != 2 || listed[0].Type != "gap" {
		t.Fatalf("want a gap for the deleted time and the new change, got %v", listed)
	}
	if deletedUntil, err := time.Parse(time.RFC3339, listed[0].To); err != nil || deletedUntil.Before(at("17:30").Add(time.Hour)) {
		t.Errorf("want everything older than a day to be deleted, got %v", listed[0])
	}
	if string(listed[1].Before) != viaLAN {
		t.Errorf("the value from before must still be known, got %v", listed[1])
	}
}

func TestImpossiblePeriodsAreRefused(t *testing.T) {
	t.Parallel()
	server := newServer(t)
	server.startRecorder()

	refusals := map[string]map[string]any{
		"in the future":     {"from": at("18:00").Format(time.RFC3339)},
		"ends before it":    {"from": at("16:50").Format(time.RFC3339), "to": at("16:40").Format(time.RFC3339)},
		"RFC 3339":          {"from": "17:45"},
		"from is missing":   {},
		"cursor is invalid": {"cursor": "nonsense"},
	}
	for reason, arguments := range refusals {
		_, err := call(server, "list_system_changes", arguments)
		expectRefusal(t, err, reason)
	}
}
