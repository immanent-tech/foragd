/*
 * Copyright (c) 2026 Immanent Tech
 * SPDX-License-Identifier: AGPL-3.0-or-later
 */

package resend

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/mail"
	"slices"
	"time"

	"github.com/immanent-tech/go-base/validation"
	"github.com/resend/resend-go/v3"
	slogctx "github.com/veqryn/slog-context"

	"github.com/immanent-tech/foragd/models"
	"github.com/immanent-tech/foragd/service"
)

type ReceivedEmail struct {
	*resend.ReceivedEmail
}

func (e *ReceivedEmail) GetID() string {
	return e.Id
}

func (e *ReceivedEmail) Timestamp() time.Time {
	ts, err := time.Parse("2006-01-02T15:04:05.999999999+07:00", e.CreatedAt)
	if err != nil {
		return time.Now().UTC()
	}
	return ts.UTC()
}

func (e *ReceivedEmail) GetSubject() string {
	return validation.SanitizeText(e.Subject, validation.DefaultMaxRunes)
}

func (e *ReceivedEmail) GetBody() string {
	switch {
	case e.Html != "":
		return validation.SanitizeHTML(e.Html)
	case e.Text != "":
		return validation.SanitizeText(e.Text, 10000)
	default:
		return ""
	}
}

func (e *ReceivedEmail) GetFrom() *mail.Address {
	var (
		from *mail.Address
		err  error
	)
	if fromHdr, ok := e.Headers["from"]; ok {
		from, err = mail.ParseAddress(fromHdr)
	} else {
		from, err = mail.ParseAddress(e.From)
	}
	if err != nil {
		return &mail.Address{
			Address: e.From,
		}
	}
	return from
}

// Validate returns a non-nil error when the ReceivedEmail contains invalid fields.
func (e *ReceivedEmail) Validate() error {
	if err := validation.Validate.Var(e.From, "required,email"); err != nil {
		return fmt.Errorf("%w: from: %w", ErrInvalidEmail, err)
	}
	if e.GetSubject() == "" {
		return fmt.Errorf("%w: empty subject", ErrInvalidEmail)
	}
	if e.GetBody() == "" {
		return fmt.Errorf("%w: empty body", ErrInvalidEmail)
	}
	return nil
}

// ExtractAttachments will extract and return the attachments on the email, if any.
func (e *ReceivedEmail) ExtractAttachments(ctx context.Context) ([]*resend.Attachment, error) {
	attachments := make([]*resend.Attachment, 0, len(e.Attachments))
	client, err := loadClient()
	if err != nil {
		return nil, fmt.Errorf("load client: %w", err)
	}
	for attachment := range slices.Values(e.Attachments) {
		if a, err := client.Emails.GetAttachmentWithContext(ctx, e.Id, attachment.Id); err != nil {
			slogctx.FromCtx(ctx).Warn("Could not fetch attachment",
				slog.String("email_id", e.Id),
				slog.String("attachment_id", attachment.Id),
				slog.Any("error", err),
			)
		} else {
			attachments = append(attachments,
				&resend.Attachment{
					Path:        a.DownloadUrl,
					Filename:    a.Filename,
					ContentType: a.ContentType,
					ContentId:   a.ContentId,
				})
		}
	}
	return attachments, nil
}

// Forward will forward the recieved email to the given addresses.
func (e *ReceivedEmail) Forward(ctx context.Context, to ...string) error {
	client, err := loadClient()
	if err != nil {
		return fmt.Errorf("load client: %w", err)
	}
	attachments, err := e.ExtractAttachments(ctx)
	if err != nil {
		slogctx.FromCtx(ctx).Warn("Could not extract some attachments.",
			slog.Any("error", err),
		)
	}
	params := &resend.SendEmailRequest{
		To:          to,
		From:        "no-reply@foragd.app",
		ReplyTo:     e.From,
		Subject:     e.Subject,
		Html:        e.Html,
		Text:        e.Text,
		Attachments: attachments,
	}

	resp, err := client.Emails.SendWithContext(ctx, params)
	if err != nil {
		return fmt.Errorf("forward email: %w", err)
	}

	slogctx.FromCtx(ctx).Debug("Forwarded email.",
		slog.String("id", resp.Id),
	)
	return nil
}

type WebhookEmailReceieved struct {
	Type      string        `json:"type,omitempty"`
	CreatedAt string        `json:"created_at,omitempty"`
	Data      EmailRecieved `json:"data"`
}

type EmailRecieved struct {
	EmailId     string       `json:"email_id,omitempty"`
	CreatedAt   string       `json:"created_at,omitempty"`
	From        string       `json:"from,omitempty"`
	To          []string     `json:"to,omitempty"`
	Bcc         []string     `json:"bcc,omitempty"`
	Cc          []string     `json:"cc,omitempty"`
	MessageId   string       `json:"message_id,omitempty"`
	Subject     string       `json:"subject,omitempty"`
	Attachments []Attachment `json:"attachments,omitempty"`
}

type UserService interface {
	GetUserBySubscriptionEmail(ctx context.Context, emails ...string) (*models.User, error)
}

type SubscriptionsService interface {
	GetAllSubscriptions(ctx context.Context) (models.Subscriptions, error)
	AddSubscriptions(ctx context.Context, subscriptions ...*models.Subscription) error
}

type ItemService interface {
	AddItems(ctx context.Context, items models.Items) (int, error)
}

// SubscriptionFactory wraps service.NewEmailSubscription.
type SubscriptionFactory func(ctx context.Context, userID string, from *mail.Address) (*models.Subscription, error)

// Receiver handles received emails.
type Receiver struct {
	subs   SubscriptionsService
	users  UserService
	items  ItemService
	newSub SubscriptionFactory
	client *Client
}

func NewReceiver(
	subs SubscriptionsService, users UserService, items ItemService,
	newSub SubscriptionFactory,
) (*Receiver, error) {
	client, err := loadClient()
	if err != nil {
		return nil, fmt.Errorf("load client: %w", err)
	}

	return &Receiver{subs, users, items, newSub, client}, nil
}

// Process processes the received email. It forwards admin emails or handles adding articles/creating subscriptions for
// a user.
func (p *Receiver) Process(ctx context.Context, details EmailRecieved) error {
	// Fetch user by to address.
	user, err := p.users.GetUserBySubscriptionEmail(ctx, details.To...)
	if err != nil {
		if apiErr, ok := errors.AsType[*models.APIError](err); ok && apiErr.StatusCode == http.StatusNotFound {
			return p.handleNonUser(ctx, &details)
		}
		return fmt.Errorf("get user by subscription email: %w", err)
	}
	// Add user to context.
	ctx = models.UserToCtx(ctx, user)

	if user.Metadata.NewsletterLimit != nil && user.Metadata.NewsletterLimit.Exceeded {
		return models.ErrEmailNewsletterLimitExceeded
	}

	from, err := mail.ParseAddress(details.From)
	if err != nil {
		slogctx.FromCtx(ctx).Warn("Unable to parse from address. Deriving manually.",
			slog.Any("error", err),
		)
		from = &mail.Address{
			Address: details.From,
		}
	}

	// Try to find an existing subscription for this email newsletter.
	var subscription *models.Subscription
	allSubscriptions, err := p.subs.GetAllSubscriptions(ctx)
	if err != nil {
		return fmt.Errorf("get user subscriptions: %w", err)
	}
	emailSubscriptions := allSubscriptions.FilterEmailIDs(from.Address)
	if len(emailSubscriptions) == 0 {
		// Create a new email subscription for this newsletter.
		var err error
		subscription, err = service.NewEmailSubscription(ctx, user.GetID(), from)
		if err != nil {
			return fmt.Errorf("create email subscription: %w", err)
		}
		// Add the new subscription.
		if err := p.subs.AddSubscriptions(ctx, subscription); err != nil {
			return fmt.Errorf("add email subscription: %w", err)
		}
	} else {
		subscription = emailSubscriptions[0]
	}

	// Retrieve the full email content and details.
	email, err := p.getFullEmail(ctx, details.EmailId)
	if err != nil {
		return fmt.Errorf("parse email: %w", err)
	}
	if err := email.Validate(); err != nil {
		return fmt.Errorf("validate email: %w", err)
	}

	// Create an Item from the email and index it.
	item := models.NewEmailItem(email, subscription)
	if _, err := p.items.AddItems(ctx, models.Items{item}); err != nil {
		return fmt.Errorf("add email item: %w", err)
	}
	return nil
}

func (p *Receiver) handleNonUser(ctx context.Context, details *EmailRecieved) error {
	valid, err := p.isValidReplyTo(details.To)
	if !valid {
		return fmt.Errorf("check valid reply to: %w", err)
	}
	if err := p.forwardAdminEmail(ctx, details); err != nil {
		return fmt.Errorf("forward admin email: %w", err)
	}
	return nil
}

func (p *Receiver) getFullEmail(ctx context.Context, id string) (*ReceivedEmail, error) {
	// Retrieve the full email content and details.
	details, err := p.client.Emails.Receiving.GetWithContext(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("get email details: %w", err)
	}

	return &ReceivedEmail{ReceivedEmail: details}, nil
}

func (p *Receiver) isValidReplyTo(to []string) (bool, error) {
	cfg, err := loadConfig()
	if err != nil {
		return false, fmt.Errorf("load config: %w", err)
	}

	// Ignore emails not explicitly addressed to our admin/catch-all address.
	if !slices.Contains(to, cfg.ReplyToEmail) {
		return false, fmt.Errorf("invalid to address: %v", to)
	}

	return true, nil
}

func (p *Receiver) forwardAdminEmail(ctx context.Context, received *EmailRecieved) error {
	cfg, err := loadConfig()
	if err != nil {
		return fmt.Errorf("load config: %w", err)
	}

	// Retrieve the full email content and details.
	email, err := p.getFullEmail(ctx, received.EmailId)
	if err != nil {
		return fmt.Errorf("parse email: %w", err)
	}
	if err := email.Validate(); err != nil {
		return fmt.Errorf("validate email: %w", err)
	}

	if err := email.Forward(ctx, cfg.AdminEmail); err != nil {
		return fmt.Errorf("forward non-user email: %w", err)
	}

	return nil
}
