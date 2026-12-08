/*
 * Copyright (c) 2026 Immanent Tech
 * SPDX-License-Identifier: AGPL-3.0-or-later
 */

package main

import (
	"context"
	"fmt"
	"log/slog"
	"maps"
	"os/signal"
	"slices"
	"strings"
	"syscall"

	slogctx "github.com/veqryn/slog-context"

	"github.com/immanent-tech/go-base/logging"
	"github.com/immanent-tech/go-base/validation"

	"github.com/immanent-tech/foragd/models"
	"github.com/immanent-tech/foragd/providers/google/youtube"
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

	resp, err := search.SearchAll(
		ctx,
		osc,
		osc.IndexReadAlias(schema.FeedsIndex),
		10000,
		search.DefaultSearchAllScrollTimeout,
		[]search.QueryOption{search.TermQuery("domain.raw", "www.youtube.com")},
	)
	if err != nil {
		panic(err)
	}

	feeds, err := resp.ExtractHits[*models.Feed]()
	if err != nil {
		panic(err)
	}
	feedMap := make(map[models.FeedID]*models.Feed)
	channels := make(map[string]models.FeedID)
	for feed := range slices.Values(feeds) {
		log := slogctx.FromCtx(ctx).With(
			slog.String("feed_id", feed.GetID()),
			slog.String("feed_title", feed.GetTitle()),
		)

		channelID := strings.TrimPrefix(feed.GetLink(), "https://www.youtube.com/channel/")
		if channelID != "" {
			channels[channelID] = feed.GetID()
			feedMap[feed.GetID()] = feed
		} else {
			log.Error("Could not determine channel ID")
		}
	}

	details, err := youtube.GetChannelDetails(slices.Collect(maps.Keys(channels)))
	if err != nil {
		panic(err)
	}

	for channel := range slices.Values(details) {
		var changed bool
		feed := feedMap[channels[channel.Id]]
		log := slogctx.FromCtx(ctx).With(
			slog.String("feed_id", feed.GetID()),
			slog.String("feed_title", feed.GetTitle()),
		)

		if channel.Snippet != nil {
			feed.Description = new(validation.SanitizeText(channel.Snippet.Description, 10000))
			changed = true
		}
		// Update any changed feeds.
		if changed {
			indexer.Add(
				ctx,
				bulk.NewAction(
					bulk.ActionIndex,
					bulk.ToIndex(osc.IndexWriteAlias(schema.FeedsIndex)),
					bulk.WithID(feed.GetID()),
					bulk.WithDoc(feed),
				),
			)
			log.Info("Feed updated")
		}
	}

	if err := indexer.Close(ctx); err != nil {
		slogctx.Error(ctx, "Failed to close indexer", slog.Any("error", err))
	}
	if err := osc.Close(); err != nil {
		slogctx.Error(ctx, "Failed to close client", slog.Any("error", err))
	}
}
