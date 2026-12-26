// Package resources measures processor, memory, disks and temperature and notices values above their limit.
package resources

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/rkulik/flight-recorder/internal/config"
	"github.com/rkulik/flight-recorder/internal/source"
)

// margin keeps a value that hovers around its limit from being listed again and again.
const margin = 5

const (
	StatusNormal     = "normal"
	StatusAboveLimit = "above limit"
)

// Limit says whether a value is above its limit.
type Limit struct {
	Status string `json:"status"`
	Limit  int    `json:"limit"`
	Unit   string `json:"unit"`
}

// Reading is what was measured at one moment. Values the server cannot measure are nil.
type Reading struct {
	ProcessorPercent   *float64
	MemoryPercent      float64
	Disks              map[string]float64
	TemperatureCelsius *float64
}

type Source struct {
	limits config.Limits
	ticks  <-chan time.Time
	read   func() (Reading, error)
}

func New(limits config.Limits, ticks <-chan time.Time, read func() (Reading, error)) *Source {
	return &Source{limits: limits, ticks: ticks, read: read}
}

func (*Source) Area() source.Area {
	return source.Resources
}

func (s *Source) Run(ctx context.Context, known map[string]json.RawMessage, emit func(source.Update)) error {
	isAbove := map[string]bool{}
	for subject, value := range known {
		var last Limit
		if err := json.Unmarshal(value, &last); err != nil {
			return fmt.Errorf("decode the last status of %s: %w", subject, err)
		}
		isAbove[subject] = last.Status == StatusAboveLimit
	}
	for {
		reading, err := s.read()
		if err != nil {
			return err
		}
		update, err := s.compare(reading, isAbove)
		if err != nil {
			return err
		}
		emit(update)
		select {
		case <-ctx.Done():
			return nil
		case <-s.ticks:
		}
	}
}

func (s *Source) compare(reading Reading, isAbove map[string]bool) (source.Update, error) {
	fullest := 0.0
	update := source.Update{Complete: []string{""}}
	check := func(subject string, value float64, limit int, unit string) error {
		threshold := float64(limit)
		if isAbove[subject] {
			threshold -= margin
		}
		isAbove[subject] = value > threshold
		described := Limit{Status: StatusNormal, Limit: limit, Unit: unit}
		if isAbove[subject] {
			described.Status = StatusAboveLimit
		}
		observation, err := source.Observe(source.Resources, subject, described)
		update.Observations = append(update.Observations, observation)

		return err
	}
	if err := check("memory", reading.MemoryPercent, s.limits.MemoryPercent, "%"); err != nil {
		return source.Update{}, err
	}
	for _, mount := range slices.Sorted(maps.Keys(reading.Disks)) {
		fullest = max(fullest, reading.Disks[mount])
		if err := check("disk "+mount, reading.Disks[mount], s.limits.DiskPercent, "%"); err != nil {
			return source.Update{}, err
		}
	}
	if reading.TemperatureCelsius != nil {
		if err := check("temperature", *reading.TemperatureCelsius, s.limits.TemperatureCelsius, "°C"); err != nil {
			return source.Update{}, err
		}
	}
	update.Measurement = &source.Measurement{
		ProcessorPercent: reading.ProcessorPercent, MemoryPercent: reading.MemoryPercent,
		DiskPercent: fullest, TemperatureCelsius: reading.TemperatureCelsius,
	}

	return update, nil
}
