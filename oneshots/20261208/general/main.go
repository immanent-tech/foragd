/*
 * Copyright (c) 2026 Immanent Tech
 * SPDX-License-Identifier: AGPL-3.0-or-later
 */

package main

import (
	"context"
	"fmt"
	"log/slog"
	"net/url"
	"os/signal"
	"slices"
	"strings"
	"syscall"
	"time"

	"codeberg.org/readeck/go-readability/v2"
	slogctx "github.com/veqryn/slog-context"

	"github.com/immanent-tech/go-base/client"
	"github.com/immanent-tech/go-base/logging"
	"github.com/immanent-tech/go-base/pkg/htmlx"
	"github.com/immanent-tech/go-base/validation"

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

	httpClient := client.New()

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
		[]search.QueryOption{search.MatchAllQuery()},
	)
	if err != nil {
		panic(err)
	}

	feeds, err := resp.ExtractHits[*models.Feed]()
	if err != nil {
		panic(err)
	}

	for feed := range slices.Values(feeds) {
		var changed bool
		log := slogctx.FromCtx(ctx).With(
			slog.String("feed_id", feed.GetID()),
			slog.String("feed_title", feed.GetTitle()),
		)
		if err := validation.Validate.Struct(feed); err != nil {
			log.Error("Feed is not valid", slog.Any("error", err))
		}

		link, err := url.Parse(feed.GetLink())
		if err != nil {
			log.Warn("Could not parse feed link", slog.Any("error", err))
		}
		sourceURL, err := url.Parse(feed.GetSourceURLs()[0])
		if err != nil {
			log.Warn("Could not parse source URL", slog.Any("error", err))
			continue
		}
		// Fix missing domain value.
		if feed.Domain == "" {
			switch {
			case link != nil:
				feed.Domain = link.Host
				changed = true
			default:
				feed.Domain = sourceURL.Host
				changed = true
			}
		}

		// Try to add a description using opengraph data.
		if feed.GetDescription() == "" {
			switch {
			case strings.Contains(feed.GetTitle(), "Google Alert"):
				feed.Description = new(feed.GetTitle())
				changed = true
			default:
				var (
					og  *htmlx.OpenGraph
					err error
				)
				if link != nil {
					og, err = htmlx.GetOpengraphData(ctx, httpClient, link.String())
				} else {
					og, err = htmlx.GetOpengraphData(ctx, httpClient, sourceURL.String())
				}
				if err != nil {
					log.Error("Could not get opengraph data.", slog.Any("error", err))
					feed.Description = nil
				} else if og.Description != "" {
					feed.Description = &og.Description
					log.Info(
						"Set feed description from opengraph data",
						slog.String("feed_description", feed.GetDescription()),
					)
					changed = true
				}
				if !changed {
					var rd readability.Article
					if link != nil {
						rd, err = readability.FromURL(link.String(), 30*time.Second)
					} else {
						rd, err = readability.FromURL(sourceURL.String(), 30*time.Second)
					}
					if err != nil {
						log.Error("Could not get readability data.", slog.Any("error", err))
						feed.Description = nil
					} else {
						if rd.Byline() != "" {
							feed.Description = new(rd.Byline())
							log.Info(
								"Set feed description from readability data",
								slog.String("feed_description", feed.GetDescription()),
							)
							changed = true
						}
					}
				}
			}
		}

		// Update any changed feeds.
		if changed {
			if err := indexer.Add(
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
	}

	if err := indexer.Close(ctx); err != nil {
		slogctx.Error(ctx, "Failed to close indexer", slog.Any("error", err))
	}
	if err := osc.Close(); err != nil {
		slogctx.Error(ctx, "Failed to close client", slog.Any("error", err))
	}
}
