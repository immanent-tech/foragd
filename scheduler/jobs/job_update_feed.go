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
	"sync"
	"time"

	"github.com/reugn/go-quartz/quartz"
	slogctx "github.com/veqryn/slog-context"

	"github.com/immanent-tech/go-base/validation"

	"github.com/immanent-tech/foragd/models"
)

const (
	updateFeedJobTimeout = 25 * time.Minute

	TypeUpdateFeed Type = "update_feed"
)

var ErrFetchFailed = errors.New("fetching feed details failed")

// TODO: this should be in the backing store for distributed checks.
var feedsInFlight sync.Map // feedID -> struct{}.

type UpdateFeedData struct {
	FeedID  models.FeedID `json:"feed_id" validate:"required,startswith=feed_"`
	Deleted bool          `json:"deleted"`
}

// NewUpdateFeedJob creates a job for updating a feed.
func NewUpdateFeedJob(ctx context.Context, feedSvc FeedsAPI, id models.FeedID) (*SerializedJob, error) {
	// Get the feed details.
	feed, err := feedSvc.GetFeed(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("get feed: %w", err)
	}
	if feed == nil {
		return nil, errors.New("get feed: feed data is nil")
	}

	trigger := NewPollTrigger(feed.GetUpdateInterval(), DefaultPollJitter)

	// Create the update feed job.
	job := &SerializedJob{
		CreatedAt:      time.Now().UTC(),
		JobDescription: new("Update feed: " + feed.GetTitle() + " (" + id + ")"),
		JobKey:         quartz.NewJobKeyWithGroup(id, TypeUpdateFeed.String()).String(),
		JobType:        TypeUpdateFeed.String(),
		JobNextRun:     models.UnixEpoch,
		JobTriggerType: TriggerTypePoll,
	}

	data, err := json.Marshal(UpdateFeedData{FeedID: id, Deleted: false})
	if err != nil {
		return nil, fmt.Errorf("create job data: %w", err)
	}
	job.JobData = new(json.RawMessage(data))

	data, err = json.Marshal(trigger)
	if err != nil {
		return nil, fmt.Errorf("marshal job trigger: %w", err)
	}
	job.JobTrigger = data

	return job, nil
}

// ExecuteUpdateFeed will execute a job that attempts to find new items for a feed and index them into the data backend.
func ExecuteUpdateFeed(ctx context.Context, job *SerializedJob) error {
	if job.JobData == nil {
		return fmt.Errorf("%w: no job data", ErrInvalidJob)
	}

	// Get the feed job data.
	var data UpdateFeedData
	if err := json.Unmarshal(*job.JobData, &data); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidJob, err)
	}
	if err := validation.Validate.Struct(data); err != nil {
		return fmt.Errorf("validate job data: %w", err)
	}

	// Skip if there is an active job for this feed.
	if _, loaded := feedsInFlight.LoadOrStore(data.FeedID, struct{}{}); loaded {
		return nil
	}
	defer feedsInFlight.Delete(data.FeedID)

	services := ServicesFromCtx(ctx)
	if services == nil {
		return errors.New("no services in context")
	}

	start := time.Now()

	ctx, cancel := context.WithTimeoutCause(ctx, updateFeedJobTimeout, errors.New("update feed timeout"))
	defer cancel()

	// Add feed id as slog attribute for log tracking.
	ctx = slogctx.With(ctx, "feed_id", data.FeedID)

	// Retrieve the feed details.
	details, err := services.Feeds.GetFeed(ctx, data.FeedID)
	switch {
	case err != nil && errors.Is(err, models.ErrNotFound):
		if err := services.Scheduler.DeleteJob(job.getJobKey()); err != nil {
			slogctx.FromCtx(ctx).Error("Cannot remove job for missing feed", slog.Any("error", err))
		}
		fallthrough
	case err != nil:
		return fmt.Errorf("get feed: %s: %w", data.FeedID, err)
	case details == nil:
		return fmt.Errorf("get feed: %s: feed data is nil", data.FeedID)
	}

	// Add additional feed details to logs.
	ctx = slogctx.With(ctx, "feed_name", details.GetTitle())

	// Stop updates if fetching is disabled.
	if details.IsDisabled() {
		slogctx.Warn(ctx, "Fetching disabled for feed.")
		return nil
	}

	slogctx.Info(ctx, "Running update feed job.")
	// Get new feed data.
	var (
		feed    *models.Feed
		feedURL string
	)
	switch details.FetchMethod {
	case models.FeedFetchMethodZyteArticles:
		// Zyte article list extraction.
		feed, feedURL, err = services.Feeds.FetchFeedUpdatesAsArticles(ctx, *details)
	case models.FeedFetchMethodDirect, models.FeedFetchMethodProxied:
		// Direct (or proxied) request.
		fallthrough
	default:
		// Assume a regular web-based feed. Fetch feed data directly.
		feed, feedURL, err = services.Feeds.FetchFeedUpdates(ctx, *details)
	}
	if err != nil {
		return fmt.Errorf("fetch feed: %w", err)
	}

	// Record the feed URL used in the logs.
	ctx = slogctx.With(ctx, "feed_url", feedURL)

	if err := services.Feeds.ApplyFeedUpdates(ctx, details, feed); err != nil {
		return fmt.Errorf("apply feed updates: %w", err)
	}

	slogctx.Info(ctx, "Finished update feed job.",
		slog.Duration("took", time.Since(start)))

	return nil
}
