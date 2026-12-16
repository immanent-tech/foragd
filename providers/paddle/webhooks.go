// Copyright 2026 Joshua Rich <joshua.rich@gmail.com>.
// SPDX-License-Identifier: 	AGPL-3.0-or-later

package paddle

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync"

	paddle "github.com/PaddleHQ/paddle-go-sdk/v5"
	"github.com/PaddleHQ/paddle-go-sdk/v5/pkg/paddlenotification"
	slogctx "github.com/veqryn/slog-context"

	"github.com/immanent-tech/foragd/models"
	"github.com/immanent-tech/foragd/providers/resend"
)

// WebhookClient is a client that handles decoding and verifying incoming Paddle webhooks.
type WebhookClient struct {
	*paddle.WebhookVerifier
}

// NewWebhookClient creates a new webhook client.
var NewWebhookClient = sync.OnceValues(func() (*WebhookClient, error) {
	if err := loadConfig(); err != nil {
		return nil, fmt.Errorf("load config: %w", err)
	}
	return &WebhookClient{WebhookVerifier: paddle.NewWebhookVerifier(cfg.WebhookSecret)}, nil
})

// Webhook represents an incoming webhook event. It is a stripped down version of the payload used to identify the event
// that can then be parsed appropriately.
type Webhook struct {
	EventID   string                           `json:"event_id"`
	EventType paddlenotification.EventTypeName `json:"event_type"`
	RawBody   []byte                           `json:"-"`
}

func HandleWebhook(ctx context.Context, userSvc UserService, emailSenderSvc EmailSender, webhook Webhook) {
	ctx = slogctx.With(ctx, "event_id", webhook.EventID)
	ctx = slogctx.With(ctx, "event_type", webhook.EventType)

	switch webhook.EventType {
	case paddlenotification.EventTypeNameCustomerCreated:
		if err := handleCustomerCreated(ctx, webhook, userSvc); err != nil {
			slogctx.Warn(ctx, "Handle customer created webhook failed", slog.Any("error", err))
		}

	case paddlenotification.EventTypeNameSubscriptionCreated:
		if err := handleSubscriptionCreated(ctx, webhook, userSvc); err != nil {
			slogctx.Warn(ctx, "Handle subscription created webhook failed", slog.Any("error", err))
		}

	case paddlenotification.EventTypeNameSubscriptionUpdated:
		if err := handleSubscriptionUpdated(ctx, webhook, userSvc); err != nil {
			slogctx.Warn(ctx, "Handle subscription updated webhook failed", slog.Any("error", err))
		}

	case paddlenotification.EventTypeNameSubscriptionCanceled:
		if err := handleSubscriptionCancelled(ctx, webhook, userSvc); err != nil {
			slogctx.Warn(ctx, "Handle subscription cancelled webhook failed", slog.Any("error", err))
		}

	case paddlenotification.EventTypeNameTransactionCompleted:
		if err := handleTransactionCompleted(ctx, webhook, userSvc, emailSenderSvc); err != nil {
			slogctx.Warn(ctx, "Handle transaction completed webhook failed", slog.Any("error", err))
		}

	case paddlenotification.EventTypeNameTransactionPaymentFailed:
		if err := handlePaymentFailed(ctx, webhook); err != nil {
			slogctx.Warn(ctx, "Handle payment failed webhook failed", slog.Any("error", err))
		}

	default:
		slogctx.FromCtx(ctx).Warn("Unhandled webhook event.",
			slog.String("event_type", string(webhook.EventType)),
		)
	}
}

func handleCustomerCreated(ctx context.Context, webhook Webhook, userSvc UserService) error {
	var customer paddlenotification.CustomerCreated
	if err := json.Unmarshal(webhook.RawBody, &customer); err != nil {
		return fmt.Errorf("unmarshal webhook: %w", err)
	}
	ctx = slogctx.With(ctx, "customer_id", customer.Data.ID)

	// Retrieve the user associated with the customer email.
	user, err := userSvc.GetUserByEmail(ctx, customer.Data.Email)
	if err != nil {
		return fmt.Errorf("get user by email: %w", err)
	}
	ctx = slogctx.With(ctx, "user_id", user.GetID())

	// Update the user's subscription.
	var userSubscription models.PaddleSubscription
	if user.HasValidSubscription() {
		userSubscription, err = user.Subscription.AsPaddleSubscription()
		if err != nil {
			return fmt.Errorf("get user subscription: %w", err)
		}
	}

	userSubscription.CustomerID = customer.Data.ID
	user.Subscription = &models.User_Subscription{}
	if err := user.Subscription.FromPaddleSubscription(userSubscription); err != nil {
		return fmt.Errorf("update user subscription: %w", err)
	}

	if err := userSvc.UpdateUser(ctx, user, map[string]any{
		"subscription_type": models.UserSubscriptionTypePaddle,
		"subscription":      user.Subscription},
	); err != nil {
		return fmt.Errorf("update user: %w", err)
	}

	slogctx.FromCtx(ctx).Info("Added customer details to user.")
	return nil
}

func handleSubscriptionCreated(ctx context.Context, webhook Webhook, userSvc UserService) error {
	var subscription paddlenotification.SubscriptionCreated
	if err := json.Unmarshal(webhook.RawBody, &subscription); err != nil {
		return fmt.Errorf("unmarshal webhook: %w", err)
	}
	ctx = slogctx.With(ctx, "subscription_id", subscription.Data.ID)
	ctx = slogctx.With(ctx, "customer_id", subscription.Data.CustomerID)

	user, err := userSvc.GetUserByCustomerID(ctx, subscription.Data.CustomerID)
	switch {
	case err != nil && !errors.Is(err, models.ErrNotFound):
		return fmt.Errorf("get user by customer id: %w", err)
	case err != nil && errors.Is(err, models.ErrNotFound):
		var err error
		user, err = addCustomerDetailsToUser(ctx, userSvc, subscription.Data.CustomerID)
		if err != nil {
			return fmt.Errorf("add customer details to user: %w", err)
		}
	}

	ctx = slogctx.With(ctx, "user_id", user.GetID())

	if err := updateUserSubscription(ctx, userSvc, user, subscription.Data); err != nil {
		return fmt.Errorf("update user subscription: %w", err)
	}

	slogctx.FromCtx(ctx).Debug("Subscription created.",
		slog.String("status", string(subscription.Data.Status)),
	)

	return nil
}

func handleSubscriptionUpdated(ctx context.Context, webhook Webhook, userSvc UserService) error {
	var subscription paddlenotification.SubscriptionUpdated
	if err := json.Unmarshal(webhook.RawBody, &subscription); err != nil {
		return fmt.Errorf("unmarshal webhook: %w", err)
	}
	ctx = slogctx.With(ctx, "subscription_id", subscription.Data.ID)
	ctx = slogctx.With(ctx, "customer_id", subscription.Data.CustomerID)

	user, err := userSvc.GetUserByCustomerID(ctx, subscription.Data.CustomerID)
	switch {
	case err != nil && !errors.Is(err, models.ErrNotFound):
		return fmt.Errorf("get user by customer id: %w", err)
	case err != nil && errors.Is(err, models.ErrNotFound):
		var err error
		user, err = addCustomerDetailsToUser(ctx, userSvc, subscription.Data.CustomerID)
		if err != nil {
			return fmt.Errorf("add customer details to user: %w", err)
		}
	}

	ctx = slogctx.With(ctx, "user_id", user.GetID())

	if err := updateUserSubscription(ctx, userSvc, user, subscription.Data); err != nil {
		return fmt.Errorf("update user subscription: %w", err)
	}

	slogctx.FromCtx(ctx).Debug("Subscription updated.",
		slog.String("status", string(subscription.Data.Status)),
	)

	return nil
}

func handleSubscriptionCancelled(ctx context.Context, webhook Webhook, userSvc UserService) error {
	var subscription paddlenotification.SubscriptionCanceled
	if err := json.Unmarshal(webhook.RawBody, &subscription); err != nil {
		return fmt.Errorf("unmarshal webhook: %w", err)
	}
	ctx = slogctx.With(ctx, "subscription_id", subscription.Data.ID)
	ctx = slogctx.With(ctx, "customer_id", subscription.Data.CustomerID)

	user, err := userSvc.GetUserByCustomerID(ctx, subscription.Data.CustomerID)
	switch {
	case err != nil && !errors.Is(err, models.ErrNotFound):
		return fmt.Errorf("get user by customer id: %w", err)
	case err != nil && errors.Is(err, models.ErrNotFound):
		var err error
		user, err = addCustomerDetailsToUser(ctx, userSvc, subscription.Data.CustomerID)
		if err != nil {
			return fmt.Errorf("add customer details to user: %w", err)
		}
	}

	ctx = slogctx.With(ctx, "user_id", user.GetID())

	if err := updateUserSubscription(ctx, userSvc, user, subscription.Data); err != nil {
		return fmt.Errorf("update user subscription: %w", err)
	}

	slogctx.FromCtx(ctx).Debug("Subscription cancelled.",
		slog.String("status", string(subscription.Data.Status)),
	)

	return nil
}

func handleTransactionCompleted(
	ctx context.Context,
	webhook Webhook,
	userSvc UserService,
	emailSenderSvc EmailSender,
) error {
	var transaction paddlenotification.TransactionCompleted
	if err := json.Unmarshal(webhook.RawBody, &transaction); err != nil {
		return fmt.Errorf("unmarshal webhook: %w", err)
	}
	ctx = slogctx.With(ctx, "transaction_id", transaction.Data.ID)
	if transaction.Data.CustomerID == nil {
		return nil
	}

	ctx = slogctx.With(ctx, "customer_id", transaction.Data.CustomerID)

	user, err := userSvc.GetUserByCustomerID(ctx, *transaction.Data.CustomerID)
	switch {
	case err != nil && !errors.Is(err, models.ErrNotFound):
		return fmt.Errorf("get user by customer id: %w", err)
	case err != nil && errors.Is(err, models.ErrNotFound):
		var err error
		user, err = addCustomerDetailsToUser(ctx, userSvc, *transaction.Data.CustomerID)
		if err != nil {
			return fmt.Errorf("add customer details to user: %w", err)
		}
	}

	ctx = slogctx.With(ctx, "user_id", user.GetID())

	// Create and send thank you email to user.
	if emailSenderSvc != nil {
		email, err := resend.NewTemplatedEmail(
			"subscription-thank-you",
			resend.WithTo(user.GetEmail()),
			resend.WithTag(resend.TagCategory, resend.TagCategoryPromotional),
			resend.WithVariable("USER_NICKNAME", user.GetNickname()),
		)
		if err != nil {
			return fmt.Errorf("generate thank you email: %w", err)
		}
		if err := emailSenderSvc.Send(ctx, resend.WithExistingEmail(email)); err != nil {
			return fmt.Errorf("send thank you email: %w", err)
		}
	} else {
		slogctx.Warn(ctx, "Not sending email. No sender service configured.")
	}

	slogctx.FromCtx(ctx).Info("Transaction completed.")

	return nil
}

func handlePaymentFailed(ctx context.Context, webhook Webhook) error {
	var transaction paddlenotification.TransactionPaymentFailed
	if err := json.Unmarshal(webhook.RawBody, &transaction); err != nil {
		return fmt.Errorf("unmarshal webhook: %w", err)
	}
	slogctx.FromCtx(ctx).Debug("Transaction payment failed.",
		slog.String("transaction_id", transaction.Data.ID),
		slog.String("customer_id", *transaction.Data.CustomerID),
	)
	// TODO: Notify customer, handle dunning.

	return nil
}
