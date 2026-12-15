/*
 * Copyright (c) 2026 Immanent Tech
 * SPDX-License-Identifier: AGPL-3.0-or-later
 */

package search

import (
	"context"
	"log/slog"
	"slices"

	"github.com/opensearch-project/opensearch-go/v5/opensearchapi"
	slogctx "github.com/veqryn/slog-context"

	"github.com/immanent-tech/foragd/providers/opensearch"
)

func Count(ctx context.Context, client *opensearch.Client, index string, options ...CountOption) (int64, error) {
	// Generate request.
	req := &opensearchapi.CountReq{
		Indices: []string{index},
		Header:  opensearch.NewRequestHeaders(ctx),
		Body:    &opensearchapi.CountBody{},
	}

	for option := range slices.Values(options) {
		option(req)
	}

	// Perform request.
	resp, err := client.Count(ctx, req)
	if err != nil {
		for _, sub := range opensearchapi.Errors(err) {
			switch e := sub.(type) {
			case *opensearchapi.PartialSearchError:
				slogctx.Warn(ctx, "Partial failure for search request.",
					slog.Int("failed_shards", e.FailedShards),
					slog.Int("total_shards", e.TotalShards),
				)
			default:
				return 0, opensearch.HandleError("count", err)
			}
		}
	}

	return resp.Count, nil
}

// CountOption is a functional option that applies to a count request.
type CountOption func(*opensearchapi.CountReq)

// WithCountQuery option sets the query used for filtering the count.
func WithCountQuery(options ...QueryOption) CountOption {
	return func(req *opensearchapi.CountReq) {
		query := &opensearchapi.CommonQueryDSLQueryContainer{}
		for option := range slices.Values(options) {
			option(query)
		}
		req.Body.Query = query
	}
}
