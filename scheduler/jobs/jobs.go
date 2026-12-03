/*
 * Copyright (c) 2026 Immanent Tech
 * SPDX-License-Identifier: AGPL-3.0-or-later
 */

package jobs

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/reugn/go-quartz/quartz"
	slogctx "github.com/veqryn/slog-context"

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
		if trigger, err := j.JobTrigger.AsPollTrigger(); err == nil {
			return &trigger
		}
	case TriggerTypeOneshot:
		if trigger, err := j.JobTrigger.AsOneShotTrigger(); err == nil {
			return &trigger
		}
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
		trigger, err := j.JobTrigger.AsOneShotTrigger()
		if err != nil {
			return false, fmt.Errorf("unmarshal trigger: %w", err)
		}
		if trigger.Expired {
			return false, nil
		}
		trigger.Expired = true
		if err = j.JobTrigger.FromOneShotTrigger(trigger); err != nil {
			return false, fmt.Errorf("marshal trigger: %w", err)
		}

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
