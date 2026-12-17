/*
 * Copyright (c) 2026 Immanent Tech
 * SPDX-License-Identifier: AGPL-3.0-or-later
 */

package ml

import (
	"fmt"

	"github.com/opensearch-project/opensearch-go/v5/plugins/ml"

	"github.com/immanent-tech/go-base/config"

	"github.com/immanent-tech/foragd/providers/opensearch"
)

const (
	configEnvPrefix = "OPENSEARCH_ML_"
)

type Config struct {
	app *config.AppConfig
}

func loadConfig() (*Config, error) {
	//  Load the app config and server config first: other components may depend on them.
	appCfg, err := config.LoadAppConfig()
	if err != nil {
		return nil, fmt.Errorf("load app config: %w", err)
	}
	// var cfg Config
	// if err := config.Load(configEnvPrefix, &cfg); err != nil {
	// 	return nil, fmt.Errorf("load server environment: %w", err)
	// }
	// if err := validation.Validate.Struct(cfg); err != nil {
	// 	return nil, fmt.Errorf("validate config: %w", err)
	// }
	return &Config{app: appCfg}, nil
}

type Client struct {
	*ml.Client

	cfg *Config
}

// NewClient creates a new OpenSearch ML client with the config defined in the environment.
func NewClient(osc *opensearch.Client) (*Client, error) {
	cfg, err := loadConfig()
	if err != nil {
		return nil, fmt.Errorf("load config: %w", err)
	}
	client := &Client{
		Client: ml.NewClient(osc.Client.Client),
		cfg:    cfg,
	}
	return client, nil
}

func (c *Client) GetEnvironment() config.Environment {
	return c.cfg.app.GetAppEnvironment()
}
