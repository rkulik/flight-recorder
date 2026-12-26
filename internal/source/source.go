// Package source defines what the recorder expects from everything it watches.
package source

import (
	"context"
	"encoding/json"
	"fmt"
)

type Area string

const (
	Network      Area = "network"
	Services     Area = "services"
	System       Area = "system"
	Resources    Area = "resources"
	Connectivity Area = "connectivity"
)

var Areas = []Area{Network, Services, System, Resources, Connectivity}

// Observation says what one thing on the server looks like. A nil value means that it is gone.
type Observation struct {
	Area    Area
	Subject string
	Value   json.RawMessage
}

// Update carries observations that belong to the same moment.
type Update struct {
	Observations []Observation
	// Complete lists subject prefixes that were read in full:
	// known subjects with such a prefix that are not observed here are gone.
	Complete []string
	// Fading lists subject prefixes that cannot be read in full:
	// known subjects with such a prefix are gone once they have not been observed for a day.
	Fading []string
	// Measurement is optional.
	Measurement *Measurement
}

// Measurement holds the values of one moment. Values the server cannot measure are nil.
type Measurement struct {
	ProcessorPercent   *float64 `json:"processor_percent,omitempty"`
	MemoryPercent      float64  `json:"memory_percent"`
	DiskPercent        float64  `json:"fullest_disk_percent"`
	TemperatureCelsius *float64 `json:"temperature_celsius,omitempty"`
}

// Source watches one area. Run gets the last known values of its area, and first emits what exists and then what changes.
// It only returns when the context ends or when it can no longer be sure to see everything.
// Emit returns once the update is stored.
type Source interface {
	Area() Area
	Run(ctx context.Context, known map[string]json.RawMessage, emit func(Update)) error
}

func Observe[Value any](area Area, subject string, value Value) (Observation, error) {
	encoded, err := json.Marshal(value)
	if err != nil {
		return Observation{}, fmt.Errorf("encode %s: %w", subject, err)
	}

	return Observation{Area: area, Subject: subject, Value: encoded}, nil
}

func ObserveGone(area Area, subject string) Observation {
	return Observation{Area: area, Subject: subject}
}
