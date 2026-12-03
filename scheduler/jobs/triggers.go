/*
 * Copyright (c) 2026 Immanent Tech
 * SPDX-License-Identifier: AGPL-3.0-or-later
 */

package jobs

import (
	"math/rand/v2"
	"strings"
	"time"

	"github.com/reugn/go-quartz/quartz"
)

const (
	DefaultPollInterval = time.Minute
	DefaultPollJitter   = 5 * time.Second
	DefaultRunOnceDelay = time.Hour
)

// Defines values for TriggerType.
const (
	TriggerTypeOneshot TriggerType = "oneshot"
	TriggerTypePoll    TriggerType = "poll"
)

// TriggerType contains a string id for a trigger.
type TriggerType string

// PollTrigger is a trigger based on an interval with a small amount of jitter.
type PollTrigger struct {
	// Interval is the interval on which the job is run.
	Interval time.Duration `json:"interval" validate:"gt=1m"`

	// Jitter is a jitter to apply to the interval.
	Jitter time.Duration `json:"jitter" validate:"gt=0s,ltfield=Interval"`
}

var _ quartz.Trigger = (*PollTrigger)(nil)

// NewPollTrigger returns a new polling job using the given interval and jitter.
func NewPollTrigger(interval, jitter any) *PollTrigger {
	return &PollTrigger{
		Interval: asDuration(interval, DefaultPollInterval),
		Jitter:   asDuration(jitter, DefaultPollJitter),
	}
}

func (t *PollTrigger) Description() string {
	return strings.Join([]string{"poll", t.Interval.String(), t.Jitter.String()}, quartz.Sep)
}

func (t *PollTrigger) NextFireTime(prev int64) (int64, error) {
	jitter := rand.NormFloat64()*float64(t.Jitter) + float64(t.Interval) // #nosec: G404
	next := prev + int64(jitter)
	return next, nil
}

// OneShotTrigger is a trigger that runs one time only.
type OneShotTrigger struct {
	// Delay is the duration into the future on which to run the job.
	Delay time.Duration `json:"delay" validate:"required,gt=0s"`

	// Expired is true if the job has been run.
	Expired bool `json:"expired" validate:"required"`
}

var _ quartz.Trigger = (*OneShotTrigger)(nil)

// NewOneShotTrigger returns a new [OneShotTrigger] with the given delay time.
func NewOneShotTrigger(delay time.Duration) *OneShotTrigger {
	return &OneShotTrigger{
		Delay: delay,
	}
}

func (t *OneShotTrigger) Description() string {
	return strings.Join([]string{"oneshot", t.Delay.String()}, quartz.Sep)
}

func (t *OneShotTrigger) NextFireTime(prev int64) (int64, error) {
	if !t.Expired {
		next := prev + t.Delay.Nanoseconds()
		return next, nil
	}
	return 0, quartz.ErrTriggerExpired
}

// asDuration will attempt to parse the given input value as a duration. If the value cannot be parsed, the given
// fallback will be returned instead.
func asDuration(input any, fallback time.Duration) time.Duration {
	var poll time.Duration
	switch value := input.(type) {
	case time.Duration:
		poll = value
	case int64:
		poll = time.Duration(value)
	case string:
		if dur, err := time.ParseDuration(value); err != nil {
			poll = fallback
		} else {
			poll = dur
		}
	}

	return poll
}
