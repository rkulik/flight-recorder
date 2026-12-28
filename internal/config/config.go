// Package config reads the settings of the owner.
package config

import (
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/BurntSushi/toml"
)

const (
	minAnswerLength = 2000
	// Far longer periods do not fit into a time.Duration.
	maxRetentionDays = 36500
	// A value counts as normal again 5 below its limit, which must be possible to reach.
	minLimit = 6

	kernel = "kernel"
)

var serviceName = regexp.MustCompile(`^[\w:.@\\-]+$`)

type Config struct {
	RetentionDays   int `toml:"retention_days"`
	MaxAnswerLength int `toml:"max_answer_length"`

	// LogServices may be read by the agent. No other logs can be.
	LogServices []string `toml:"log_services"`
	// LookupName is looked up regularly to check whether names can be looked up at all.
	LookupName string `toml:"lookup_name"`
	Limits     Limits `toml:"limits"`
}

type Limits struct {
	MemoryPercent      int `toml:"memory_percent"`
	DiskPercent        int `toml:"disk_percent"`
	TemperatureCelsius int `toml:"temperature_celsius"`
}

func Default() Config {
	return Config{
		RetentionDays:   30,
		MaxAnswerLength: 20000,
		LookupName:      "debian.org",
		Limits:          Limits{MemoryPercent: 90, DiskPercent: 90, TemperatureCelsius: 80},
	}
}

// Load returns the defaults if the file does not exist.
func Load(path string) (Config, error) {
	settings := Default()
	metadata, err := toml.DecodeFile(path, &settings)
	if errors.Is(err, os.ErrNotExist) {
		return settings, nil
	}
	if err != nil {
		return Config{}, fmt.Errorf("read settings: %w", err)
	}
	if unknown := metadata.Undecoded(); len(unknown) > 0 {
		return Config{}, fmt.Errorf("read settings: %s has an unknown setting %q", path, unknown[0])
	}
	for index, service := range settings.LogServices {
		settings.LogServices[index] = NormalizeService(service)
	}
	if err := settings.validate(); err != nil {
		return Config{}, fmt.Errorf("read settings: %s: %w", path, err)
	}

	return settings, nil
}

// NormalizeService allows to leave out the ending, like systemctl does.
func NormalizeService(name string) string {
	if name == kernel || strings.HasSuffix(name, ".service") {
		return name
	}

	return name + ".service"
}

func (c Config) Retention() time.Duration {
	return time.Duration(c.RetentionDays) * 24 * time.Hour
}

func (c Config) validate() error {
	if c.RetentionDays < 1 || c.RetentionDays > maxRetentionDays {
		return fmt.Errorf("retention_days must be between 1 and %d", maxRetentionDays)
	}
	if c.MaxAnswerLength < minAnswerLength {
		return fmt.Errorf("max_answer_length must be at least %d", minAnswerLength)
	}
	if c.LookupName == "" {
		return errors.New("lookup_name must not be empty")
	}
	for _, service := range c.LogServices {
		if !serviceName.MatchString(service) {
			return fmt.Errorf("log_services contains %q, which is not the name of a service", service)
		}
	}
	for name, percent := range map[string]int{"memory_percent": c.Limits.MemoryPercent, "disk_percent": c.Limits.DiskPercent} {
		if percent < minLimit || percent > 100 {
			return fmt.Errorf("%s must be between %d and 100", name, minLimit)
		}
	}
	if c.Limits.TemperatureCelsius < minLimit {
		return fmt.Errorf("temperature_celsius must be at least %d", minLimit)
	}

	return nil
}
