package scripted

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/rkulik/flight-recorder/internal/config"
)

func TestRetentionHasLimits(t *testing.T) {
	t.Parallel()
	for days, isAllowed := range map[int]bool{0: false, 1: true, 36500: true, 36501: false, 999999: false} {
		path := filepath.Join(t.TempDir(), "config.toml")
		if err := os.WriteFile(path, fmt.Appendf(nil, "retention_days = %d\n", days), 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := config.Load(path)
		if isAllowed && err != nil {
			t.Errorf("want %d days to be allowed, got %v", days, err)
		}
		if !isAllowed {
			expectRefusal(t, err, "retention_days must be between 1 and 36500")
		}
	}
}
