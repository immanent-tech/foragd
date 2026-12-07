/*
 * Copyright (c) 2026 Immanent Tech
 * SPDX-License-Identifier: AGPL-3.0-or-later
 */

package cli

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/go-resty/resty/v2"
	slogctx "github.com/veqryn/slog-context"

	"github.com/immanent-tech/foragd/providers/opensearch"
	"github.com/immanent-tech/foragd/providers/opensearch/bulk"
	"github.com/immanent-tech/foragd/service"
)

type services struct {
	items         *service.ItemService
	feeds         *service.FeedService
	users         *service.UserService
	subscriptions *service.SubscriptionService
	imports       *service.ImportService
	indexer       *bulk.Indexer
	httpClient    *resty.Client
	osc           *opensearch.Client
}

func loadServices(ctx context.Context) (*services, error) {
	osc, err := opensearch.GetClient()
	if err != nil {
		slogctx.Warn(ctx, "Failed to load opensearch client", slog.Any("error", err))
		// return nil, fmt.Errorf("load opensearch client: %w", err)
	}
	indexer, err := bulk.New(osc)
	if err != nil {
		slogctx.Warn(ctx, "Failed to load bulk indexer", slog.Any("error", err))
	}
	httpClient := service.NewHTTPClient()
	itemsSvc, err := service.LoadItemsService(ctx, osc, indexer, httpClient)
	if err != nil {
		return nil, fmt.Errorf("load items service: %w", err)
	}
	feedsSvc, err := service.LoadFeedsService(ctx, osc, indexer, httpClient, itemsSvc)
	if err != nil {
		return nil, fmt.Errorf("load feeds service: %w", err)
	}
	usersSvc, err := service.LoadUsersService(ctx, osc)
	if err != nil {
		return nil, fmt.Errorf("load users service: %w", err)
	}
	subscriptionsSvc, err := service.LoadSubscriptionsService(ctx, osc, indexer, itemsSvc, feedsSvc, usersSvc)
	if err != nil {
		return nil, fmt.Errorf("load subscriptions service: %w", err)
	}
	importsSvc, err := service.LoadImportsService(ctx, osc, indexer, feedsSvc, subscriptionsSvc, usersSvc)
	if err != nil {
		return nil, fmt.Errorf("load imports service: %w", err)
	}

	return &services{
		items:         itemsSvc,
		feeds:         feedsSvc,
		users:         usersSvc,
		subscriptions: subscriptionsSvc,
		imports:       importsSvc,
		httpClient:    httpClient,
		indexer:       indexer,
		osc:           osc,
	}, nil
}

func (s *services) close(ctx context.Context) error {
	var errs []error

	if err := s.imports.Close(); err != nil {
		errs = append(errs, err)
	}
	if err := s.subscriptions.Close(); err != nil {
		errs = append(errs, err)
	}
	if err := s.users.Close(); err != nil {
		errs = append(errs, err)
	}
	if err := s.feeds.Close(); err != nil {
		errs = append(errs, err)
	}
	if err := s.items.Close(); err != nil {
		errs = append(errs, err)
	}
	if err := s.indexer.Close(ctx); err != nil {
		errs = append(errs, err)
	}
	if err := s.osc.Close(); err != nil {
		errs = append(errs, err)
	}

	return errors.Join(errs...)
}
