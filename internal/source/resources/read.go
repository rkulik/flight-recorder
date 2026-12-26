package resources

import (
	"bufio"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

// Reader reads from the kernel. It keeps the last processor times, because the load is what happened in between.
type Reader struct {
	busy  uint64
	total uint64
}

func (r *Reader) Read() (Reading, error) {
	processor, err := r.readProcessor()
	if err != nil {
		return Reading{}, err
	}
	memory, err := readMemory()
	if err != nil {
		return Reading{}, err
	}
	disks, err := readDisks()
	if err != nil {
		return Reading{}, err
	}

	return Reading{ProcessorPercent: processor, MemoryPercent: memory, Disks: disks, TemperatureCelsius: readTemperature()}, nil
}

func (r *Reader) readProcessor() (*float64, error) {
	content, err := os.ReadFile("/proc/stat")
	if err != nil {
		return nil, fmt.Errorf("read processor load: %w", err)
	}
	line, _, _ := strings.Cut(string(content), "\n")
	fields := strings.Fields(line)
	if len(fields) < 9 {
		return nil, errors.New("read processor load: unexpected /proc/stat")
	}
	var total, idle uint64
	// The fields after these eight are already part of user and nice.
	for index, field := range fields[1:9] {
		value, err := strconv.ParseUint(field, 10, 64)
		if err != nil {
			return nil, fmt.Errorf("read processor load: %w", err)
		}
		total += value
		if index == 3 || index == 4 {
			idle += value
		}
	}
	busy, lastBusy, lastTotal := total-idle, r.busy, r.total
	r.busy, r.total = busy, total
	if lastTotal == 0 || total <= lastTotal || busy < lastBusy {
		return nil, nil
	}
	load := round(100 * float64(busy-lastBusy) / float64(total-lastTotal))

	return &load, nil
}

func readMemory() (float64, error) {
	file, err := os.Open("/proc/meminfo")
	if err != nil {
		return 0, fmt.Errorf("read memory: %w", err)
	}
	defer func() { _ = file.Close() }()
	values := map[string]float64{}
	lines := bufio.NewScanner(file)
	for lines.Scan() {
		fields := strings.Fields(lines.Text())
		if len(fields) < 2 {
			continue
		}
		if value, err := strconv.ParseFloat(fields[1], 64); err == nil {
			values[strings.TrimSuffix(fields[0], ":")] = value
		}
	}
	if err := lines.Err(); err != nil {
		return 0, fmt.Errorf("read memory: %w", err)
	}
	if values["MemTotal"] == 0 {
		return 0, errors.New("read memory: unexpected /proc/meminfo")
	}

	return round(100 * (1 - values["MemAvailable"]/values["MemTotal"])), nil
}

type disk struct {
	mount string
	used  float64
	free  float64
}

// readDisks covers the root and every other local file system that can fill up.
func readDisks() (map[string]float64, error) {
	content, err := os.ReadFile("/proc/self/mounts")
	if err != nil {
		return nil, fmt.Errorf("read disks: %w", err)
	}
	disks := map[string]disk{}
	for line := range strings.Lines(string(content)) {
		fields := strings.Fields(line)
		if len(fields) < 3 {
			continue
		}
		name, mount, kind := fields[0], decodeMount(fields[1]), fields[2]
		if kind == "zfs" {
			// All file systems of a pool share its space.
			name, _, _ = strings.Cut(name, "/")
		}
		known, isKnown := disks[name]
		if !canFillUp(name, mount, kind) || isKnown && kind != "zfs" && mount != "/" {
			continue
		}
		measured, isMeasured := readDisk(mount)
		if !isMeasured {
			continue
		}
		if isKnown && kind == "zfs" {
			measured.used += known.used
			if mount != "/" {
				measured.mount = known.mount
			}
		}
		disks[name] = measured
	}
	percents := map[string]float64{}
	for _, measured := range disks {
		percents[measured.mount] = round(100 * measured.used / (measured.used + measured.free))
	}

	return percents, nil
}

func canFillUp(name string, mount string, kind string) bool {
	if mount == "/" || kind == "zfs" {
		return true
	}
	alwaysFull := []string{"squashfs", "iso9660", "erofs", "udf"}
	isLocal := strings.HasPrefix(name, "/dev/") && name != "/dev/fuse"

	return isLocal && !slices.Contains(alwaysFull, kind) && isDirectory(mount)
}

// readDisk counts like df: the blocks reserved for root count as used up.
func readDisk(mount string) (disk, bool) {
	var stats unix.Statfs_t
	if err := unix.Statfs(mount, &stats); err != nil || stats.Blocks == 0 {
		return disk{}, false
	}
	size := float64(stats.Bsize)

	return disk{mount: mount, used: float64(stats.Blocks-stats.Bfree) * size, free: float64(stats.Bavail) * size}, true
}

// readTemperature returns the hottest sensor, or nil if there is none.
func readTemperature() *float64 {
	zones, err := filepath.Glob("/sys/class/thermal/thermal_zone*/temp")
	if err != nil {
		return nil
	}
	var hottest *float64
	for _, zone := range zones {
		content, err := os.ReadFile(zone) //nolint:gosec // the path comes from the pattern above
		if err != nil {
			continue
		}
		thousandths, err := strconv.ParseFloat(strings.TrimSpace(string(content)), 64)
		celsius := round(thousandths / 1000)
		isPlausible := err == nil && celsius > 0 && celsius < 150
		if isPlausible && (hottest == nil || celsius > *hottest) {
			hottest = &celsius
		}
	}

	return hottest
}

func isDirectory(path string) bool {
	info, err := os.Stat(path)

	return err == nil && info.IsDir()
}

func decodeMount(mount string) string {
	return strings.NewReplacer(`\040`, " ", `\011`, "\t", `\012`, "\n", `\134`, `\`).Replace(mount)
}

func round(value float64) float64 {
	return math.Round(value*10) / 10
}
