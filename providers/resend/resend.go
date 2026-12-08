/*
 * Copyright (c) 2026 Immanent Tech
 * SPDX-License-Identifier: AGPL-3.0-or-later
 */

package resend

import (
	"errors"
	"fmt"
	"net/http"
	"sync"

	"github.com/resend/resend-go/v3"

	"github.com/immanent-tech/go-base/config"
	"github.com/immanent-tech/go-base/validation"
)

const (
	// ConfigEnvPrefix is the prefix applied to environment variables for configuring Resend.
	ConfigEnvPrefix = "RESEND_"

	// TagUserID is a tag containing a user ID.
	TagUserID string = "user_id"
	// TagCategory is a tag containing a category.
	TagCategory string = "category"
	// TagCategoryPromotional is the promotional category.
	TagCategoryPromotional string = "promotional"
	// TagCategoryAccount is the account category.
	TagCategoryAccount string = "account"
	// TagCategorySupport is the support category.
	TagCategorySupport string = "support"
)

var ErrInvalidEmail = errors.New("email is invalid")

// Config is the configuration values for the Resend service.
type Config struct {
	WebHookSecret string `koanf:"webhooksecret" validate:"required"`
	APIKey        string `koanf:"apikey"        validate:"required"`
	AdminEmail    string `koanf:"adminemail"    validate:"required,email"`
	ReplyToEmail  string `koanf:"replyto"       validate:"required,email"`
	Key           string `koanf:"key"           validate:"required"`
	Salt          string `koanf:"salt"          validate:"required"`
}

// loadConfig loads the Resend configuration and ensures this is only done one time, no matter how many times it is
// called.
var loadConfig = sync.OnceValues(func() (*Config, error) {
	var cfg Config
	if err := config.Load(ConfigEnvPrefix, &cfg); err != nil {
		return nil, fmt.Errorf("load environment variables: %w", err)
	}

	if err := validation.Validate.Struct(cfg); err != nil {
		return nil, fmt.Errorf("validate config: %w", err)
	}
	return &cfg, nil
})

type Client struct {
	*resend.Client

	Config *Config
}

// loadClient loads the resend API client and ensures this is only done one time, no matter how many times it is called.
var loadClient = sync.OnceValues(func() (*Client, error) {
	cfg, err := loadConfig()
	if err != nil {
		return nil, fmt.Errorf("load config: %w", err)
	}
	return &Client{
		Client: resend.NewClient(cfg.APIKey),
		Config: cfg,
	}, nil
})

// Verifier handles verification of incoming webhook data.
type Verifier struct {
	*Client
}

func NewVerifier() (*Verifier, error) {
	client, err := loadClient()
	if err != nil {
		return nil, fmt.Errorf("load client: %w", err)
	}
	return &Verifier{
		Client: client,
	}, nil
}

// Verify performs verification of the webhook data received in the given request.
func (v *Verifier) Verify(req *http.Request, body []byte) error {
	// Extract Svix headers.
	headers := resend.WebhookHeaders{
		Id:        req.Header.Get("svix-id"),
		Timestamp: req.Header.Get("svix-timestamp"),
		Signature: req.Header.Get("svix-signature"),
	}

	// Verify the webhook.
	if err := v.Webhooks.Verify(&resend.VerifyWebhookOptions{
		Payload:       string(body),
		Headers:       headers,
		WebhookSecret: v.Config.WebHookSecret,
	}); err != nil {
		return fmt.Errorf("verfication failed: %w", err)
	}

	return nil
}
