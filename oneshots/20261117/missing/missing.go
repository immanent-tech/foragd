/*
 * Copyright (c) 2026 Immanent Tech
 * SPDX-License-Identifier: AGPL-3.0-or-later
 */

package main

import (
	"context"
	"fmt"
	"log/slog"
	"os/signal"
	"slices"
	"syscall"

	slogctx "github.com/veqryn/slog-context"

	"github.com/immanent-tech/go-base/logging"

	"github.com/immanent-tech/foragd/models"
	"github.com/immanent-tech/foragd/providers/opensearch"
	"github.com/immanent-tech/foragd/providers/opensearch/bulk"
	"github.com/immanent-tech/foragd/providers/opensearch/search"
	"github.com/immanent-tech/foragd/schema"
)

func main() {
	ctx, cancelFunc := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer cancelFunc()
	ctx = slogctx.NewCtx(ctx, logging.New())

	osc, err := opensearch.GetClient()
	if err != nil {
		panic(fmt.Errorf("load opensearch client: %w", err))
	}

	// httpClient := client.New()

	indexer, err := bulk.New(osc)
	if err != nil {
		slogctx.Warn(ctx, "Failed to load bulk indexer", slog.Any("error", err))
	}

	oldResp, err := search.SearchAll(
		ctx,
		osc,
		"feeds-production-20261204121237-000000",
		10000,
		search.DefaultSearchAllScrollTimeout,
		[]search.QueryOption{search.MatchAllQuery()},
	)
	if err != nil {
		panic(err)
	}
	oldFeeds, err := oldResp.ExtractHits[*models.Feed]()
	if err != nil {
		panic(err)
	}

	newResp, err := search.SearchAll(
		ctx,
		osc,
		"feeds-production-20261204121237-000001",
		10000,
		search.DefaultSearchAllScrollTimeout,
		[]search.QueryOption{search.MatchAllQuery()},
	)
	if err != nil {
		panic(err)
	}
	newFeeds, err := newResp.ExtractHits[*models.Feed]()
	if err != nil {
		panic(err)
	}

	missing := diffOneSide[*models.Feed, models.FeedID](oldFeeds, newFeeds, func(f *models.Feed) models.FeedID {
		return f.GetID()
	})

	for feed := range slices.Values(missing) {
		log := slogctx.FromCtx(ctx).With(
			slog.String("feed_id", feed.GetID()),
			slog.String("feed_title", feed.GetTitle()),
		)

		if indexer.Add(
			ctx,
			bulk.NewAction(
				bulk.ActionIndex,
				bulk.ToIndex(osc.IndexWriteAlias(schema.FeedsIndex)),
				bulk.WithID(feed.GetID()),
				bulk.WithDoc(feed),
			),
		); err != nil {
			log.Error("Could not add feed", slog.Any("error", err))
		}
	}

	if err := indexer.Close(ctx); err != nil {
		slogctx.Error(ctx, "Failed to close indexer", slog.Any("error", err))
	}
	if err := osc.Close(); err != nil {
		slogctx.Error(ctx, "Failed to close client", slog.Any("error", err))
	}
}

func diffOneSide[T any, K comparable](a, b []T, key func(T) K) []T {
	inB := make(map[K]struct{}, len(b))
	for _, x := range b {
		inB[key(x)] = struct{}{}
	}

	out := make([]T, 0, len(a))
	for _, x := range a {
		if _, ok := inB[key(x)]; !ok {
			out = append(out, x)
		}
	}
	return out
}
