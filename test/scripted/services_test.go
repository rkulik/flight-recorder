package scripted

import (
	"encoding/json"
	"testing"
	"time"
)

const (
	running = `{"state":"running","started":"2026-03-10T08:00:00Z"}`
	failed  = `{"state":"failed","result":"exit-code"}`
)

func TestFailedServiceIsAProblemEvenDaysLater(t *testing.T) {
	t.Parallel()
	server := newServer(t)
	server.settings.RetentionDays = 1
	server.services.become("web.service", running)
	server.startRecorder()
	server.services.change("web.service", failed)
	server.pass(26 * time.Hour)

	current := ask[state](server, "get_system_state", nil)

	for _, listed := range current.Problems {
		if listed.Subject == "web.service" {
			return
		}
	}
	t.Errorf("want the failed service as a problem, got %+v", current.Problems)
}

func TestChangesOfOneArea(t *testing.T) {
	t.Parallel()
	server := newServer(t)
	server.startRecorder()
	server.network.change(route, viaLAN)
	server.services.change("web.service", running)
	server.services.change("web.service", failed)

	from := at("17:00").Format(time.RFC3339)
	listed := server.list(map[string]any{"from": from, "area": "services"}).Entries

	expectEntries(t, listed, "17:00 web.service ->"+running, "17:00 web.service "+running+"->"+failed)
	_, err := call(server, "list_system_changes", map[string]any{"from": from, "area": "weather"})
	expectRefusal(t, err, "network, services, system, resources, connectivity")
}

func TestNewStartSaysHowTheServerWentDown(t *testing.T) {
	t.Parallel()
	endings := map[string]func(*server){
		"not clean": func(server *server) { server.cutPower() },
		"clean": func(server *server) {
			server.isDown = true
			server.stop()
			server.isDown = false
		},
		"unknown": func(server *server) { server.stop() },
	}
	for want, end := range endings {
		t.Run(want, func(t *testing.T) {
			t.Parallel()
			server := newServer(t)
			server.startRecorder()
			server.pass(time.Minute)
			end(server)
			server.pass(time.Minute)
			server.bootID = "boot-2"
			server.startRecorder()

			listed := server.listSince("17:00").Entries

			var boot struct {
				PreviousShutdown string `json:"previous_shutdown"`
				Started          string `json:"started"`
			}
			last := listed[len(listed)-1]
			if last.Subject != "boot" || json.Unmarshal(last.After, &boot) != nil {
				t.Fatalf("want the new start, got %v", listed)
			}
			if boot.PreviousShutdown != want || shorten(boot.Started) != "17:02" {
				t.Errorf("want %q at 17:02, got %+v", want, boot)
			}
		})
	}
}
