package scripted

import (
	"testing"

	"github.com/rkulik/flight-recorder/internal/clock"
)

// Go compares two times by their monotonic readings if both have one, which would hide every jump of the clock.
func TestTimeOfDayHasNoMonotonicReading(t *testing.T) {
	t.Parallel()
	read, _ := clock.System{}.Read()

	if now := (clock.System{}).Now(); now != now.Round(0) || read != read.Round(0) {
		t.Errorf("want times without a monotonic reading, got %v and %v", now, read)
	}
}
