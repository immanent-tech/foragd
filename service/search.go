// Copyright 2026 Joshua Rich <joshua.rich@gmail.com>.
// SPDX-License-Identifier: 	AGPL-3.0-or-later

package service

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"time"

	"github.com/opensearch-project/opensearch-go/v5/opensearchapi"
	slogctx "github.com/veqryn/slog-context"
	"go.opentelemetry.io/otel/codes"

	"github.com/immanent-tech/foragd/models"
	"github.com/immanent-tech/foragd/providers/opensearch/search"
	"github.com/immanent-tech/foragd/schema"
)

// standardSearchResultsClause is the search clause for searching items without semantic search. It can be combined with
// [semanticSearchResultsClause] to perform a hybrid/fusion search.
func standardSearchResultsClause(ctx context.Context, request *models.SearchRequest) search.QueryOption {
	// Get user.
	user := models.UserFromCtx(ctx)
	if user == nil {
		slogctx.Warn(ctx, "Could not retrieve user from context to build search results clause.")
		return nil
	}
	// Get user subscriptions.
	allSubscriptions := models.SubscriptionsFromCtx(ctx)
	if len(allSubscriptions) == 0 {
		slogctx.Warn(ctx, "Could not retrieve user subscriptions from context to build search results clause.")
		return nil
	}
	subscriptions := allSubscriptions.FilterByIDs(request.Subscriptions...)

	// Must match either: search term in any of the fields, or, matches directly as a search-as-you-type (same as
	// search suggestion).
	return search.BoolQuery(
		search.WithBoolMust(
			search.BoolQuery(
				search.WithBoolFilter(
					search.BoolQuery(
						// Must satisfy user global filters.
						ArticleFiltersQueryClause(user.GetSettings().GlobalFilters),
						// Must be in the given user subscriptions.
						search.WithBoolShould(
							BuildItemQueries(user, request.View, subscriptions)...,
						),
					),
				),
				search.WithBoolShould(
					// Boost items that are from a favorite subscription.
					search.TermsQuery(
						"feed_id",
						subscriptions.FilterByView(models.ViewFavorites).GetFeedIDs(),
						search.WithQueryBoost(2.0),
					),
					// Boost items that are close to today's date.
					search.DistanceFeatureDateQuery("published", "now", request.Pivot()),
					search.DistanceFeatureDateQuery("updated", "now", request.Pivot()),
				),
				search.WithBoolMust(
					search.BoolQuery(
						search.WithBoolShould(
							// Boost match title exactly.
							search.TermQuery("title.exact", request.Text, search.WithQueryBoost(10.0)),
							// Simple query string across most fields. Boost title and description matches.
							search.SimpleQueryStringQuery(
								request.Text,
								[]string{
									"title^3",
									"description^2",
									"content",
									"categories",
									"authors",
									"contributors",
								},
								search.WithSimpleQueryStringQueryOperator(search.OperatorAnd),
							),
						),
					),
				),
			),
		),
	)
}

// semanticSearchResultsClause is the search clause for searching items using semantic search.  It can be combined with
// [standardSearchResultsClause] to perform a hybrid/fusion search.
func semanticSearchResultsClause(request *models.SearchRequest) search.QueryOption {
	// Perform semantic search on content field for text.
	return search.MatchQuery("content_semantic", request.Text)
}

// searchSuggestionsClause is the search clause for generating item suggestions. It's a stripped down search optimised
// for returning results quicker than a regular search.
func searchSuggestionsClause(ctx context.Context, request *models.SearchRequest) search.QueryOption {
	// Get user.
	user := models.UserFromCtx(ctx)
	if user == nil {
		slogctx.Warn(ctx, "Could not retrieve user from context to build search results clause.")
		return nil
	}
	// Get user subscriptions.
	allSubscriptions := models.SubscriptionsFromCtx(ctx)
	if len(allSubscriptions) == 0 {
		slogctx.Warn(ctx, "Could not retrieve user subscriptions from context to build search results clause.")
		return nil
	}
	subscriptions := allSubscriptions.FilterByIDs(request.Subscriptions...)

	// Must match either: search term in any of the fields, or, matches directly as a search-as-you-type (same as
	// search suggestion).
	return search.BoolQuery(
		search.WithBoolMust(
			search.BoolQuery(
				search.WithBoolFilter(
					search.BoolQuery(
						// Must satisfy user global filters.
						ArticleFiltersQueryClause(user.GetSettings().GlobalFilters),
						// Must be in the given user subscriptions.
						search.WithBoolShould(
							BuildItemQueries(user, request.View, subscriptions)...,
						),
					),
				),
				search.WithBoolShould(
					// Boost items that are from a favorite subscription.
					search.TermsQuery(
						"feed_id",
						subscriptions.FilterByView(models.ViewFavorites).GetFeedIDs(),
						search.WithQueryBoost(2.0),
					),
				),
				search.WithBoolMust(
					search.BoolQuery(
						search.WithBoolShould(
							// Search-as-you-type-query.
							search.TermQuery("title.exact", request.Text, search.WithQueryBoost(10.0)),
							search.SearchAsYouTypeQuery(request.Text, "title"),
							search.SearchAsYouTypeQuery(request.Text, "description"),
						),
					),
				),
			),
		),
	)
}

// QueryItems will search the items index for items matching the given [search.QueryOption].
func (s *ItemService) QueryItems(
	ctx context.Context,
	query search.QueryOption,
	from int,
	count int,
	sort *models.Sort,
) (models.Items, string, error) {
	ctx, span := tracer.Start(ctx, "QueryItems")
	defer span.End()

	// Perform search.
	resp, err := search.Search(
		ctx,
		s.osc,
		s.osc.IndexReadAlias(schema.ItemsIndex),
		search.WithQuery(query),
		search.WithFrom(from),
		search.WithSize(count),
		search.WithSort(ItemSortCombinations(sort)),
		search.WithSourceFilters(
			nil,
			[]string{"content_embedding", "content_chunks", "description_embedding", "description_chunks"},
		),
	)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())

		return nil, "", models.NewAPIError(http.StatusInternalServerError, fmt.Errorf("search items: %w", err))
	}
	items, lastSortValue, err := resp.ExtractHits[*models.Item]()
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		return nil, "", models.NewAPIError(http.StatusInternalServerError, fmt.Errorf("extract items: %w", err))
	}

	// Parse last search after value into pagination.
	newPagination, err := search.EncodePagination[string](lastSortValue)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		return nil, "", models.ErrInvalidParams
	}

	// Update cache.
	for item := range slices.Values(items) {
		s.Invalidate(item.GetID())
		s.Set(item.GetID(), item)
	}
	return items, newPagination, nil
}

// SuggestItems will return item suggestions based on the [models.SearchRequest] values.
func (s *ItemService) SuggestItems(
	ctx context.Context,
	request *models.SearchRequest,
) (models.Items, error) {
	ctx, span := tracer.Start(ctx, "SuggestItems")
	defer span.End()

	items, _, err := s.QueryItems(ctx, searchSuggestionsClause(ctx, request), 0, 9, &request.Sort)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		return nil, fmt.Errorf("query items: %w", err)
	}

	return items, nil
}

// RetrieveItems will retrieve a [models.Items] slice of items matching the given [*models.SearchRequest]. The request
// supports pagination and will return the next set of results as appropriate.
func (s *ItemService) RetrieveItems(
	ctx context.Context,
	request *models.SearchRequest,
) (models.Items, models.Pagination, error) {
	ctx, span := tracer.Start(ctx, "RetrieveItems")
	defer span.End()

	user := models.UserFromCtx(ctx)
	if user == nil {
		span.RecordError(models.ErrCtxValueNotFound)
		span.SetStatus(codes.Error, models.ErrCtxValueNotFound.Error())
		return nil, models.Pagination{}, fmt.Errorf("retrieve items: get user: %w", models.ErrCtxValueNotFound)
	}

	resp, err := search.Search(
		ctx,
		s.osc,
		s.osc.IndexReadAlias(schema.ItemsIndex),
		search.WithQuery(
			search.HybridQuery(
				nil,
				models.DefaultSearchSize*2,
				standardSearchResultsClause(ctx, request),
				// semanticSearchResultsClause(request),
			),
		),
		search.WithSearchPipeline("hybrid-pipeline"), // Workaround until fusion mode supported in opensearch-go
		search.WithFrom(request.GetFrom()),
		search.WithSize(request.GetCount()),
		search.WithSort(ItemSortCombinations(&request.Sort)),
		search.WithSourceFilters(
			nil,
			[]string{"content_embedding", "content_chunks", "description_embedding", "description_chunks"},
		),
	)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		return nil, models.Pagination{}, fmt.Errorf("search items: %w", err)
	}
	items, _, err := resp.ExtractHits[*models.Item]()
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		return nil, models.Pagination{}, fmt.Errorf("extract items: %w", err)
	}
	// Update cache.
	for item := range slices.Values(items) {
		s.Invalidate(item.GetID())
		s.Set(item.GetID(), item)
	}
	// Parse last search after value into pagination.
	return items, models.Pagination{From: request.GetFrom() + request.GetCount()}, nil
}

// getSearchResultsStatus calculates stats (newest item timestamp, total hits) for a search request.
func (s *ItemService) getSearchResultsStats(
	ctx context.Context,
	request *models.SearchRequest,
) (time.Time, int64, error) {
	ctx, span := tracer.Start(ctx, "getSearchResultsLastUpdate")
	defer span.End()

	user := models.UserFromCtx(ctx)
	if user == nil {
		span.RecordError(models.ErrCtxValueNotFound)
		span.SetStatus(codes.Error, models.ErrCtxValueNotFound.Error())
		return models.UnixEpoch, 0, fmt.Errorf("retrieve items: get user: %w", models.ErrCtxValueNotFound)
	}

	resp, err := search.Search(ctx, s.osc, s.osc.IndexReadAlias(schema.ItemsIndex),
		search.WithQuery(
			search.HybridQuery(
				nil,
				models.DefaultSearchSize*2,
				standardSearchResultsClause(ctx, request),
				// semanticSearchResultsClause(request),
			),
		),
		search.WithAggregation(
			"last_update",
			search.MaxAggregation(
				"published",
				search.WithMetricAggregationMissingValue(time.UnixMilli(0).UTC().UnixMilli()),
			),
		),
		search.WithSearchPipeline("hybrid-pipeline"), // Workaround until fusion mode supported in opensearch-go
		search.WithSize(0),
		search.WithSort(search.NewSortOptions(search.WithSortField("_doc"))),
		search.WithTrackScores(false),
	)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		return models.UnixEpoch, 0, fmt.Errorf("search items: %w", err)
	}

	// Get total hits.
	var totalHits int64
	if resp.Hits.Total != nil {
		hits, err := resp.Hits.Total.TotalHits()
		if err == nil {
			totalHits = hits.Value
		}
	}

	// Get timestamp of latest result.
	maxAgg, err := search.ExtractAggregation[opensearchapi.CommonAggregationsSingleMetricAggregateBase](
		"last_update",
		resp.Aggregations,
	)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		return models.UnixEpoch, totalHits, fmt.Errorf("extract max aggregation: %w", err)
	}

	if maxAgg.Value != nil {
		// NOTE: OpenSearch aggregations work in milliseconds for numeric values.
		return time.UnixMilli(int64(*maxAgg.Value)).UTC(), totalHits, nil
	}

	return models.UnixEpoch, totalHits, errors.New("no max agg value")
}

// CountSearchResults will return an approximate count of the number of items that would match the given
// [*models.SearchRequest], published within the last 5 minutes.
func (s *ItemService) CountSearchResults(ctx context.Context, request *models.SearchRequest) (int64, error) {
	ctx, span := tracer.Start(ctx, "CountSearchResults")
	defer span.End()

	user := models.UserFromCtx(ctx)
	if user == nil {
		span.RecordError(models.ErrCtxValueNotFound)
		span.SetStatus(codes.Error, models.ErrCtxValueNotFound.Error())
		return 0, fmt.Errorf("get user details: %w", models.ErrCtxValueNotFound)
	}

	// Override the published within on the search request to last 5 minutes for updates.
	request.PublishedWithin = models.SearchRequestPublishedWithinLast5mins

	// Perform search.
	count, err := search.Count(ctx, s.osc, s.osc.IndexReadAlias(schema.ItemsIndex),
		search.WithCountQuery(
			search.HybridQuery(
				nil,
				models.DefaultSearchSize*2,
				standardSearchResultsClause(ctx, request),
				// semanticSearchResultsClause(request),
			),
		),
	)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		return 0, fmt.Errorf("search items: %w", err)
	}

	return count, nil
}

// GetTopItemCategoriesForSearchResults returns a [models.Categories] slice containing the top categories from items
// that match the given [*models.SearchRequest].
func (s *ItemService) GetTopItemCategoriesForSearchResults(
	ctx context.Context,
	request *models.SearchRequest,
) (models.Categories, error) {
	ctx, span := tracer.Start(ctx, "GetTopItemCategoriesForSearchResults")
	defer span.End()

	user := models.UserFromCtx(ctx)
	if user == nil {
		span.RecordError(models.ErrCtxValueNotFound)
		span.SetStatus(codes.Error, models.ErrCtxValueNotFound.Error())
		return nil, fmt.Errorf("retrieve items: get user: %w", models.ErrCtxValueNotFound)
	}

	// Perform aggregation.
	resp, err := search.Search(ctx, s.osc, s.osc.IndexReadAlias(schema.ItemsIndex),
		search.WithQuery(
			search.HybridQuery(
				nil,
				models.DefaultSearchSize*2,
				standardSearchResultsClause(ctx, request),
				// semanticSearchResultsClause(request),
			),
		),
		search.WithSearchPipeline("hybrid-pipeline"), // Workaround until fusion mode supported in opensearch-go
		search.WithSize(0),
		search.WithAggregation(
			"TopCategories",
			search.TermsAggregation(
				search.WithTermsAggregationField("categories.raw"),
				search.WithTermsAggregationSize(10),
			),
		),
	)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		return nil, fmt.Errorf("aggregate articles: %w", err)
	}

	categoriesAgg, err := search.ExtractAggregation[opensearchapi.CommonAggregationsStringTermsAggregate](
		"TopCategories",
		resp.Aggregations,
	)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		return nil, fmt.Errorf("extract aggregation: %w", err)
	}

	categories := make(models.Categories, 0, len(categoriesAgg.Buckets))
	for bucket := range slices.Values(categoriesAgg.Buckets) {
		if bucket.Key == "" {
			continue
		}
		categories = append(categories, bucket.Key)
	}
	return nil, nil
}
