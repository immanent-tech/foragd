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
	"time"

	"github.com/reugn/go-quartz/quartz"
	slogctx "github.com/veqryn/slog-context"

	"github.com/immanent-tech/foragd/models"
)

const TypeClearDeletedFeeds Type = "clear_deleted_feeds"

type ClearDeletedFeedsData struct {
	Checkpoint time.Time `json:"checkpoint"`
}

// NewClearDeletedFeedsJob creates a job for clearing deleted feeds.
func NewClearDeletedFeedsJob() (*SerializedJob, error) {
	job := &SerializedJob{
		CreatedAt:      time.Now().UTC(),
		JobDescription: new("Clear deleted feeds."),
		JobKey:         quartz.NewJobKey(TypeClearDeletedFeeds.String()).String(),
		JobType:        TypeClearDeletedFeeds.String(),
		JobNextRun:     models.UnixEpoch,
		JobTriggerType: TriggerTypePoll,
	}

	data, err := json.Marshal(ClearDeletedFeedsData{
		Checkpoint: models.UnixEpoch,
	})
	if err != nil {
		return nil, fmt.Errorf("marshal job data: %w", err)
	}
	job.JobData = new(json.RawMessage(data))

	data, err = json.Marshal(NewPollTrigger(24*time.Hour, 5*time.Minute))
	if err != nil {
		return nil, fmt.Errorf("marshal job trigger: %w", err)
	}
	job.JobTrigger = data

	return job, nil
}

// ExecuteClearDeletedFeeds runs a job that will look for update feed jobs marked for deletion and remove them from
// the scheduler queue. Jobs marked for deletion are marked by the update feed job themselves when they cannot find
// their feed in the feeds index, which indicates the feed was deleted.
func ExecuteClearDeletedFeeds(ctx context.Context, job *SerializedJob) error {
	if job.JobData == nil {
		return fmt.Errorf("%w: no job data", ErrInvalidJob)
	}

	var data ClearDeletedFeedsData
	if err := json.Unmarshal(*job.JobData, &data); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidJob, err)
	}

	services := ServicesFromCtx(ctx)
	if services == nil {
		return errors.New("no services in context")
	}

	start := time.Now()

	slogctx.FromCtx(ctx).DebugContext(ctx, "Clearing deleted feeds.",
		slog.Time("since", data.Checkpoint),
	)

	if err := services.Scheduler.ClearDeletedFeedJobs(ctx); err != nil {
		return fmt.Errorf("clear deleted feed jobs: %w", err)
	}

	// Update the job data (checkpoint).
	marshaled, err := json.Marshal(ClearDeletedFeedsData{
		Checkpoint: models.UnixEpoch,
	})
	if err != nil {
		return fmt.Errorf("create job data: %w", err)
	}
	job.JobData = new(json.RawMessage(marshaled))
	if err := services.Scheduler.UpdateJob(ctx, job); err != nil {
		return fmt.Errorf("update job: %w", err)
	}

	slogctx.FromCtx(ctx).Debug("Finished clearing deleted feeds.",
		slog.Duration("took", time.Since(start)))

	return nil
}
