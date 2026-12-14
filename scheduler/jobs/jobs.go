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
	"strings"
	"time"

	"github.com/reugn/go-quartz/quartz"
	slogctx "github.com/veqryn/slog-context"

	"github.com/immanent-tech/foragd/models"
	gerror "github.com/immanent-tech/foragd/providers/google/error"
)

// Type defines the type of job.
type Type string

func (t Type) String() string {
	return string(t)
}

var (
	ErrExecuteJobFailed = errors.New("could not execute job")
	ErrCreateJobFailed  = errors.New("create job failed")
	ErrMarshalJobFailed = errors.New("could not marshal job")
	ErrInvalidJob       = errors.New("invalid job")
	ErrNoJob            = errors.New("no job found")
)

// SerializedJob represents a scheduled job stored in the queue.
type SerializedJob struct {
	// CreatedAt records when the object was created in the database.
	CreatedAt models.CreatedAt `json:"created_at" validate:"required"`

	// JobData contains job-specific data.
	JobData *json.RawMessage `json:"job_data,omitempty"`

	// JobDescription is a summary of what the job does.
	JobDescription *string `json:"job_description,omitempty"`

	// JobKey is a unique identifier for the job.
	JobKey string `json:"job_key" validate:"required"`

	// JobNextRun is the next run time of the job.
	JobNextRun time.Time `json:"job_next_run" validate:"required"`

	// JobOptions are additional options for the job.
	JobOptions *quartz.JobDetailOptions `json:"job_options,omitempty"`

	// JobTrigger is a trigger for a job.
	JobTrigger json.RawMessage `json:"job_trigger"`

	// JobTriggerType contains a string id for a trigger.
	JobTriggerType TriggerType `json:"job_trigger_type" validate:"oneof=poll oneshot"`

	// JobType indicates the type of job.
	JobType string `json:"job_type" validate:"required"`

	// PrimaryTerm is the primary term assigned to the document for the indexing operation.
	PrimaryTerm *int64 `json:"-" validate:"omitempty,gt=0"`

	// SeqNo is The sequence number assigned to the document for the indexing operation. Sequence numbers are used to
	// ensure an older version of a document doesn't overwrite a newer version.
	SeqNo *int64 `json:"-" validate:"omitempty,gt=0"`

	// UpdatedAt records when the object was last updated in the database.
	UpdatedAt models.UpdatedAt `json:"updated_at,omitempty" validate:"omitnil"`
}

var _ quartz.ScheduledJob = (*SerializedJob)(nil)

func (j *SerializedJob) GetID() string {
	return j.JobKey
}

func (j *SerializedJob) GetType() Type {
	return Type(j.JobType)
}

func (j *SerializedJob) JobDetail() *quartz.JobDetail {
	return quartz.NewJobDetail(j, j.getJobKey())
}

func (j *SerializedJob) Trigger() quartz.Trigger {
	switch j.JobTriggerType {
	case TriggerTypePoll:
		var pollTrigger PollTrigger
		if err := json.Unmarshal(j.JobTrigger, &pollTrigger); err != nil {
			return nil
		}
		return &pollTrigger
	case TriggerTypeOneshot:
		var oneShotTrigger OneShotTrigger
		if err := json.Unmarshal(j.JobTrigger, &oneShotTrigger); err != nil {
			return nil
		}
		return &oneShotTrigger
	}
	return nil
}

func (j *SerializedJob) NextRunTime() int64 {
	return j.JobNextRun.UnixNano()
}

func (j *SerializedJob) getJobKey() *quartz.JobKey {
	jobKeyVals := strings.Split(j.JobKey, quartz.Sep)
	if jobKeyVals[1] != "" {
		return quartz.NewJobKeyWithGroup(jobKeyVals[1], jobKeyVals[0])
	}
	return quartz.NewJobKey(jobKeyVals[0])
}

var _ quartz.Job = (*SerializedJob)(nil)

func (j *SerializedJob) Description() string {
	if j.JobDescription != nil {
		return *j.JobDescription
	}
	return ""
}

func (j *SerializedJob) Execute(ctx context.Context) error {
	// Check whether the job should execute and bail early if required.
	ok, err := j.shouldExecute(ctx)
	if err != nil {
		return fmt.Errorf("should execute: %w", err)
	}
	if !ok {
		return nil
	}

	// Run the appropriate execution method for the job.
	switch j.GetType() {
	case TypeGetNewFeeds:
		return safeExecute(ctx, j, ExecuteGetNewFeeds)
	case TypeUpdateFeed:
		return safeExecute(ctx, j, ExecuteUpdateFeed)
	case TypeClearDeletedFeeds:
		return safeExecute(ctx, j, ExecuteClearDeletedFeeds)
	case TypeUserEmail:
		return safeExecute(ctx, j, ExecuteUserEmail)
	case TypeRunImports:
		return safeExecute(ctx, j, ExecuteRunImportsJob)
	case TypeRestartFeedUpdates:
		return safeExecute(ctx, j, ExecuteRestartFeedUpdates)
	case TypeRemoveUnsubscribedFeedJobs:
		return safeExecute(ctx, j, ExecuteRemoveUnsubscribedFeedJobs)
	}

	// Fail if we can't find an execution method (i.e., not implemented).
	slogctx.Warn(ctx, "Could not determine execution method for job.",
		slog.String("job_key", j.JobKey),
		slog.String("job_description", *j.JobDescription),
	)
	return nil
}

// shouldExecute will perform some additional logic on jobs for some triggers like [OneShotTrigger] which can expire. It
// returns a bool indicating whether the job should run and a non-nil error if one occurred.
func (j *SerializedJob) shouldExecute(ctx context.Context) (bool, error) {
	switch j.JobTriggerType { //nolint:gocritic // leave for future switch expansion.
	case TriggerTypeOneshot:
		var trigger OneShotTrigger
		if err := json.Unmarshal(j.JobTrigger, &trigger); err != nil {
			return false, fmt.Errorf("unmarshal trigger: %w", err)
		}
		if trigger.Expired {
			return false, nil
		}
		trigger.Expired = true
		data, err := json.Marshal(trigger)
		if err != nil {
			return false, fmt.Errorf("marshal trigger: %w", err)
		}
		j.JobTrigger = data

		services := ServicesFromCtx(ctx)
		if services == nil {
			return false, errors.New("no services in context")
		}

		// Update the job (delete then reschedule).
		if err := services.Scheduler.DeleteJob(j.getJobKey()); err != nil {
			return false, fmt.Errorf("delete job: %w", err)
		}
		if err := services.Scheduler.ScheduleJob(j.JobDetail(), j.Trigger()); err != nil {
			return false, fmt.Errorf("reschedule job: %w", err)
		}
	}
	return true, nil
}

func safeExecute(
	ctx context.Context,
	job *SerializedJob,
	executeFn func(ctx context.Context, job *SerializedJob) error,
) error {
	defer func() {
		if rvr := recover(); rvr != nil {
			// Log to GCP error console.
			switch v := rvr.(type) {
			case error:
				gerror.ReportError(v)
			default:
				gerror.ReportError(fmt.Errorf("panic: %v", v))
			}
		}
	}()
	return executeFn(ctx, job)
}

func UnmarshalJob(job quartz.ScheduledJob) (*SerializedJob, error) {
	serialized, ok := job.JobDetail().Job().(*SerializedJob)
	if !ok {
		return nil, fmt.Errorf("unsupported job type: %T", job)
	}
	serialized.JobNextRun = time.Unix(0, job.NextRunTime())
	serialized.UpdatedAt = time.Now().UTC()
	return serialized, nil
}
