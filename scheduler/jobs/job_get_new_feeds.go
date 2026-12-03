/*
 * Copyright (c) 2026 Immanent Tech
 * SPDX-License-Identifier: AGPL-3.0-or-later
 */

package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync/atomic"
	"time"

	"github.com/reugn/go-quartz/matcher"
	"github.com/reugn/go-quartz/quartz"
	slogctx "github.com/veqryn/slog-context"
	"golang.org/x/sync/errgroup"

	"github.com/immanent-tech/foragd/models"
)

const (
	// addFeedTimeout is the maximum time to spend trying to add a feed.
	addFeedTimeout = 10 * time.Minute

	TypeGetNewFeeds Type = "get_new_feeds"
)

var getNewFeedsRunning atomic.Bool

type GetNewFeedsData struct {
	Checkpoint time.Time `json:"checkpoint"`
}

// NewGetNewFeedsJob creates a job for checking for new feeds.
func NewGetNewFeedsJob() (*SerializedJob, error) {
	job := &SerializedJob{
		CreatedAt:      time.Now().UTC(),
		JobDescription: new("Find and schedule jobs to update feeds."),
		JobKey:         quartz.NewJobKey(TypeGetNewFeeds.String()).String(),
		JobType:        TypeGetNewFeeds.String(),
		JobNextRun:     models.UnixEpoch,
		JobTriggerType: TriggerTypePoll,
	}

	data, err := json.Marshal(GetNewFeedsData{Checkpoint: models.UnixEpoch})
	if err != nil {
		return nil, fmt.Errorf("create job data: %w", err)
	}
	job.JobData = new(json.RawMessage(data))

	data, err = json.Marshal(NewPollTrigger(DefaultPollInterval, DefaultPollJitter))
	if err != nil {
		return nil, fmt.Errorf("marshal job trigger: %w", err)
	}
	job.JobTrigger = data

	return job, nil
}

// ExecuteGetNewFeeds runs a job that will look for newly added feeds and schedule new jobs to fetch item updates for
// them.
func ExecuteGetNewFeeds(ctx context.Context, job *SerializedJob) error {
	// Singleton runner flag
	if wasRunning := getNewFeedsRunning.Swap(true); wasRunning {
		return errors.New("job is running")
	}
	defer func() {
		getNewFeedsRunning.Store(false)
	}()

	services := ServicesFromCtx(ctx)
	if services == nil {
		return errors.New("no services in context")
	}

	log := slogctx.FromCtx(ctx)

	start := time.Now()

	// Find new feeds.
	newFeeds, err := services.Feeds.GetNewFeedsSince(ctx, models.UnixEpoch)
	if err != nil {
		return fmt.Errorf("get new feeds since: %w", err)
	}
	if len(newFeeds) > 0 {
		log.Info("Found new feeds to process.",
			slog.Int("count", len(newFeeds)),
		)
	}

	// Get job keys for existing feed jobs.
	existingJobKeys, err := services.Scheduler.GetJobKeys(matcher.JobGroupEquals(string(TypeUpdateFeed)))
	if err != nil {
		return fmt.Errorf("get job keys: %w", err)
	}
	existing := make(map[string]struct{}, len(existingJobKeys))
	for _, k := range existingJobKeys {
		existing[k.Name()] = struct{}{}
	}

	const maxConcurrentWorkers = 25
	var (
		g      errgroup.Group
		added  atomic.Int64
		failed atomic.Int64
	)
	g.SetLimit(maxConcurrentWorkers)

	// Fan-out: spawn workers
	for feed := range slices.Values(newFeeds) {
		// Early exit if context cancelled
		if ctx.Err() != nil {
			log.Warn("Cancelled get new feeds job.",
				slog.Int64("added", added.Load()),
				slog.Duration("took", time.Since(start)))
			break
		}
		log := log.With(slog.String("feed_id", feed.GetID()))
		if _, ok := existing[feed.GetID()]; ok {
			log.Debug("Job already scheduled for feed (likely waiting for first run).")
			continue // Already scheduled, waiting on next fetch.
		}
		g.Go(func() error {
			if err := addFeedWithTimeout(ctx, services, feed); err != nil {
				log.Error("Unable to add feed job",
					slog.Any("error", err))
				// Log error but don't return it — one bad feed shouldn't stop the rest
				failed.Add(1)
				return nil
			}
			added.Add(1)
			return nil
		})
	}

	// Wait for all workers to complete
	_ = g.Wait()

	log.Info("Finished get new feeds job.",
		slog.Int64("added", added.Load()),
		slog.Int64("failed", failed.Load()),
		slog.Duration("took", time.Since(start)))

	return nil
}

func addFeedWithTimeout(ctx context.Context, s *Services, feed *models.Feed) error {
	ctx, cancel := context.WithTimeoutCause(ctx, addFeedTimeout,
		errors.New("exceeded max add feed timeout"))
	defer cancel()
	ctx = slogctx.With(ctx, "feed_id", feed.GetID(), "feed_name", feed.GetTitle())
	return AddFeedJob(ctx, s.Scheduler, s.Feeds, feed)
}

func AddFeedJob(
	ctx context.Context,
	scheduler SchedulerAPI,
	feedSvc FeedsAPI,
	feed *models.Feed,
) error {
	// Create update feed job.
	job, err := NewUpdateFeedJob(ctx, feedSvc, feed.GetID())
	if err != nil {
		return fmt.Errorf("new update feed job: %w", err)
	}

	ctx = slogctx.With(ctx,
		slog.String("job_id", job.JobDetail().JobKey().String()),
		slog.String("job_schedule", job.Trigger().Description()),
	)

	log := slogctx.FromCtx(ctx)

	// Do an initial run of the job.
	log.Info("Performing initial execution of update feed job.")
	if err := safeExecute(ctx, job, ExecuteUpdateFeed); err != nil {
		log.Warn("Failed initial run of update feed job. Pausing.",
			slog.Any("error", err),
		)
		feed.LastFetched = time.Now().UTC()
		if err := feedSvc.UpdateFeed(ctx, feed); err != nil {
			log.Error("Unable to update last fetched.",
				slog.Any("error", err),
			)
		}
	}
	// Schedule the new job.
	if err = scheduler.ScheduleJob(job.JobDetail(), job.Trigger()); err != nil {
		return fmt.Errorf("schedule update feed job: %w", err)
	}
	log.Info("Added update feed job.")

	return nil
}
