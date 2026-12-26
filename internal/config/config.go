// Package config reads the settings of the owner.
package config

import (
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/BurntSushi/toml"
)

const minAnswerLength = 2000

type Config struct {
	RetentionDays   int `toml:"retention_days"`
	MaxAnswerLength int `toml:"max_answer_length"`
}

func Default() Config {
	return Config{RetentionDays: 30, MaxAnswerLength: 20000}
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
	if err := settings.validate(); err != nil {
		return Config{}, fmt.Errorf("read settings: %s: %w", path, err)
	}

	return settings, nil
}

func (c Config) Retention() time.Duration {
	return time.Duration(c.RetentionDays) * 24 * time.Hour
}

func (c Config) validate() error {
	if c.RetentionDays < 1 {
		return errors.New("retention_days must be at least 1")
	}
	if c.MaxAnswerLength < minAnswerLength {
		return fmt.Errorf("max_answer_length must be at least %d", minAnswerLength)
	}

	return nil
}
