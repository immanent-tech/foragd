// Copyright 2026 Joshua Rich <joshua.rich@gmail.com>.
// SPDX-License-Identifier: 	AGPL-3.0-or-later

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

	"github.com/immanent-tech/go-base/validation"

	"github.com/immanent-tech/foragd/models"
	"github.com/immanent-tech/foragd/providers/resend"
)

const TypeUserEmail Type = "user_email_job"

type UserEmailData struct {
	UserID  models.UserID `json:"user_id"  validate:"required,startswith=user_"`
	EmailID string        `json:"email_id" validate:"required"`
}

// NewUserEmailJob create a one-shot job to email the user an app tip after a delay as part of onboarding/retention.
func NewUserEmailJob(
	userID models.UserID,
	emailTemplateID models.EmailTemplateID,
	delay time.Duration,
) (*SerializedJob, error) {
	// Create the update feed job.
	job := &SerializedJob{
		CreatedAt:      time.Now().UTC(),
		JobDescription: new("Send user tip email: " + userID + ": " + emailTemplateID + ")"),
		JobKey: quartz.NewJobKeyWithGroup(
			emailTemplateID,
			TypeUserEmail.String()+"_"+userID).String(),
		JobType:        TypeUserEmail.String(),
		JobNextRun:     models.UnixEpoch,
		JobTriggerType: TriggerTypeOneshot,
	}
	data, err := json.Marshal(UserEmailData{UserID: userID, EmailID: emailTemplateID})
	if err != nil {
		return nil, fmt.Errorf("create job data: %w", err)
	}
	job.JobData = new(json.RawMessage(data))

	data, err = json.Marshal(NewOneShotTrigger(delay))
	if err != nil {
		return nil, fmt.Errorf("marshal job trigger: %w", err)
	}
	job.JobTrigger = data

	return job, nil
}

func ExecuteUserEmail(ctx context.Context, job *SerializedJob) error {
	if job.JobData == nil {
		return fmt.Errorf("%w: no job data", ErrInvalidJob)
	}

	var data UserEmailData
	if err := json.Unmarshal(*job.JobData, &data); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidJob, err)
	}
	if err := validation.Validate.Struct(data); err != nil {
		return fmt.Errorf("validate job data: %w", err)
	}

	services := ServicesFromCtx(ctx)
	if services == nil {
		return errors.New("no services in context")
	}

	// Bail if no email sender service configured.
	if services.EmailSender == nil {
		slogctx.Warn(ctx, "Not running user email job. No sender service configured.")
		return nil
	}

	start := time.Now()

	// Get user details.
	user, err := services.Users.GetUser(ctx, data.UserID)
	if err != nil {
		return fmt.Errorf("get user: %w", err)
	}

	// Don't send tips if user has requested not to receive promotional emails.
	if !user.Metadata.PromotionalEmail {
		return nil
	}

	// Generate token for unsubscribe link.
	unsubscribeToken, err := resend.EncodeEmail(user.GetEmail())
	if err != nil {
		return fmt.Errorf("generate unsubscribe token: %w", err)
	}

	nickname := user.GetNickname()
	if nickname == "" {
		nickname = "there"
	}

	// Create and send email to user.
	email, err := resend.NewTemplatedEmail(
		data.EmailID,
		resend.WithTo(user.GetEmail()),
		resend.WithTag(resend.TagCategory, resend.TagCategoryPromotional),
		resend.WithVariable("USER_NICKNAME", nickname),
		resend.WithVariable("USER_UNSUBSCRIBE_LINK", "/unsubscribe/"+unsubscribeToken),
	)
	if err != nil {
		return fmt.Errorf("create new tip email %s: %w", data.EmailID, err)
	}
	if err := services.EmailSender.Send(ctx, resend.WithExistingEmail(email)); err != nil {
		return fmt.Errorf("send tip email %s: %w", data.EmailID, err)
	}

	slogctx.FromCtx(ctx).Debug("Finished user tips job.",
		slog.String("tip", data.EmailID),
		slog.Duration("took", time.Since(start)))

	return nil
}
