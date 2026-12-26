//go:build container

package container

import (
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// The package is built by GoReleaser: PACKAGE is the path of its .deb file.
func TestPackageInstallsAndLeavesNothingBehind(t *testing.T) {
	path := os.Getenv("PACKAGE")
	if path == "" {
		t.Skip("PACKAGE is not set")
	}
	t.Parallel()
	server := startServerFrom(t, baseImage)
	if output, err := exec.Command("docker", "cp", path, server.id+":/root/package.deb").CombinedOutput(); err != nil {
		t.Fatalf("copy package: %v\n%s", err, output)
	}
	eventually(t, func() error {
		return exec.Command("docker", "exec", server.id, "systemctl", "is-active", "--quiet", "dbus.socket").Run()
	})
	server.run("apt-get install -y /root/package.deb")
	session := server.connect()
	server.waitUntilRecording(session)

	server.run("sed -i 's/^# log_services = .*/log_services = [\"flight-recorder\"]/' /etc/flight-recorder/config.toml")
	server.run("apt-get install -y --reinstall /root/package.deb && journalctl --sync")
	server.run("grep --quiet '^log_services' /etc/flight-recorder/config.toml")
	answer := search(t, server.connect(), map[string]any{"from": time.Now().Add(-time.Minute).Format(time.RFC3339)})
	if !strings.Contains(answer.quoted(), "flight-recorder.service: Started") {
		t.Errorf("want the start of the recorder in the logs, got\n%s", answer.quoted())
	}

	server.run("systemctl disable --now flight-recorder && apt-get install -y --reinstall /root/package.deb")
	server.run("! systemctl is-active flight-recorder")
	server.run("systemctl enable flight-recorder && apt-get remove -y flight-recorder && apt-get install -y /root/package.deb")
	server.run("systemctl is-active flight-recorder")

	server.run("apt-get purge -y flight-recorder")
	left := server.run("ls -d /etc/flight-recorder /var/lib/flight-recorder /usr/bin/flight-recorder /etc/systemd/system/multi-user.target.wants/flight-recorder.service 2>/dev/null; getent passwd flight-recorder; true")
	if left != "" {
		t.Errorf("want nothing to be left, got\n%s", left)
	}
}
