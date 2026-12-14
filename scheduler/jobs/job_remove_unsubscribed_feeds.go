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
	"maps"
	"slices"
	"time"

	"github.com/opensearch-project/opensearch-go/v5/opensearchapi"
	"github.com/reugn/go-quartz/matcher"
	"github.com/reugn/go-quartz/quartz"
	slogctx "github.com/veqryn/slog-context"

	"github.com/immanent-tech/foragd/models"
	"github.com/immanent-tech/foragd/providers/opensearch/search"
	"github.com/immanent-tech/foragd/schema"
)

const TypeRemoveUnsubscribedFeedJobs Type = "remove_unsubscribed_feed_jobs"

type RemoveUnsubscribedFeedJobsData struct{}

// NewRemoveUnsubscribedFeedJobs creates a job for clearing deleted feeds.
func NewRemoveUnsubscribedFeedJobs() (*SerializedJob, error) {
	job := &SerializedJob{
		CreatedAt:      time.Now().UTC(),
		JobDescription: new("Remove update feed jobs for feeds with no subscribers."),
		JobKey:         quartz.NewJobKey(TypeRemoveUnsubscribedFeedJobs.String()).String(),
		JobType:        TypeRemoveUnsubscribedFeedJobs.String(),
		JobNextRun:     models.UnixEpoch,
		JobTriggerType: TriggerTypePoll,
	}

	data, err := json.Marshal(NewPollTrigger(24*time.Hour, 5*time.Minute))
	if err != nil {
		return nil, fmt.Errorf("marshal job trigger: %w", err)
	}
	job.JobTrigger = data

	return job, nil
}

// ExecuteRemoveUnsubscribedFeedJobs runs a job that will remoe all active update feed jobs where the feed no longer has
// any subscribers.
func ExecuteRemoveUnsubscribedFeedJobs(ctx context.Context, job *SerializedJob) error {
	services := ServicesFromCtx(ctx)
	if services == nil {
		return errors.New("no services in context")
	}

	existingJobKeys, err := services.Scheduler.GetJobKeys(matcher.JobGroupEquals(string(TypeUpdateFeed)))
	if err != nil {
		return fmt.Errorf("get job keys: %w", err)
	}
	existing := make(map[string]*quartz.JobKey, len(existingJobKeys))
	for _, k := range existingJobKeys {
		existing[k.Name()] = k
	}

	// Perform a terms aggregation to get subscriber counts for each feed with a scheduled job.
	resp, err := search.Search(
		ctx,
		services.OpenSearchClient,
		services.OpenSearchClient.IndexReadAlias(schema.SubscriptionsIndex),
		search.WithQuery(
			search.TermsQuery("feed_data.feed_id", slices.Collect(maps.Keys(existing))),
		),
		search.WithSize(0),
		search.WithTrackTotalHits(false),
		search.WithTrackScores(false),
		search.WithAggregation(
			"subscriber_count",
			search.TermsAggregation(
				search.WithTermsAggregationField("feed_data.feed_id"),
				search.WithTermsAggregationSize(len(existing)),
				search.WithTermsAggregationMinDocCount(0),
			),
		),
	)
	if err != nil {
		return fmt.Errorf("query subscribers: %w", err)
	}

	// Extract the subscriber counts aggregation.
	feeds, err := search.ExtractAggregation[opensearchapi.CommonAggregationsStringTermsAggregate](
		"subscriber_count",
		resp.Aggregations,
	)
	if err != nil {
		return fmt.Errorf("extract aggregation: %w", err)
	}

	// Collect all update feed jobs for feeds with no subscribers.
	unsubscribedJobs := make([]*quartz.JobKey, 0)
	for feed := range slices.Values(feeds.Buckets) {
		feedID := feed.Key
		if feed.DocCount == 0 {
			if jobKey, ok := existing[feedID]; ok {
				unsubscribedJobs = append(unsubscribedJobs, jobKey)
			}
		}
	}

	// Remove jobs for feeds with no subcribers.
	for job := range slices.Values(unsubscribedJobs) {
		if err := services.Scheduler.DeleteJob(job); err != nil {
			slogctx.Warn(
				ctx,
				"Could not remove job for feed with no subscribers",
				slog.String("job_id", job.String()),
				slog.Any("error", err),
			)
			continue
		}
		slogctx.Info(
			ctx,
			"Removed job for feed with no subscribers",
			slog.String("job_id", job.String()),
		)
	}

	return nil
}
