/*
 * Copyright (c) 2026 Immanent Tech
 * SPDX-License-Identifier: AGPL-3.0-or-later
 */

package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"net/mail"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/maypok86/otter/v2"
	"github.com/opensearch-project/opensearch-go/v5/opensearchapi"
	slogctx "github.com/veqryn/slog-context"
	"github.com/zeebo/xxh3"
	"go.opentelemetry.io/otel/codes"
	"golang.org/x/sync/errgroup"

	"github.com/immanent-tech/go-base/validation"

	"github.com/immanent-tech/foragd/models"
	"github.com/immanent-tech/foragd/providers/opensearch"
	"github.com/immanent-tech/foragd/providers/opensearch/bulk"
	"github.com/immanent-tech/foragd/providers/opensearch/doc"
	"github.com/immanent-tech/foragd/providers/opensearch/search"
	"github.com/immanent-tech/foragd/schema"
)

// SubscriptionService holds a cache and backend connection for handling [models.Subscription] objects.
type SubscriptionService struct {
	*otter.Cache[models.UserID, *UserSubscriptions]

	osc     *opensearch.Client
	indexer *bulk.Indexer

	itemsSvc *ItemService
	feedsSvc *FeedService
	usersSvc *UserService

	userLoader otter.LoaderFunc[models.UserID, *UserSubscriptions]

	closer closeOnce
}

func (s *SubscriptionService) get(
	ctx context.Context,
	userID models.UserID,
) (*UserSubscriptions, error) {
	subscriptionsCache, err := s.Get(ctx, userID, s.userLoader)
	switch {
	case err != nil && errors.Is(err, otter.ErrNotFound):
		// span.RecordError(err)
		// span.SetStatus(codes.Error, err.Error())
		return nil, fmt.Errorf("get user subscription cache: %w", models.ErrNotFound)
	case err != nil:
		// span.RecordError(err)
		// span.SetStatus(codes.Error, err.Error())
		return nil, fmt.Errorf("get user subscription cache: %w", err)
	}
	return subscriptionsCache, nil
}

type UserSubscriptions struct {
	*otter.Cache[models.SubscriptionID, *models.Subscription]

	userID     models.UserID
	loader     otter.LoaderFunc[models.SubscriptionID, *models.Subscription]
	bulkLoader otter.BulkLoaderFunc[models.SubscriptionID, *models.Subscription]
}

func (s *UserSubscriptions) get(
	ctx context.Context,
	subscriptionID models.SubscriptionID,
) (*models.Subscription, error) {
	subscription, err := s.Get(ctx, subscriptionID, s.loader)
	switch {
	case err != nil && errors.Is(err, otter.ErrNotFound):
		// span.RecordError(err)
		// span.SetStatus(codes.Error, err.Error())
		return nil, fmt.Errorf("get user subscription cache: %w", models.ErrNotFound)
	case err != nil:
		// span.RecordError(err)
		// span.SetStatus(codes.Error, err.Error())
		return nil, fmt.Errorf("get user subscription cache: %w", err)
	}
	return subscription, nil
}

func (s *UserSubscriptions) bulkGet(
	ctx context.Context,
	subscriptionIDs ...models.SubscriptionID,
) (models.Subscriptions, error) {
	results, err := s.BulkGet(ctx, subscriptionIDs, s.bulkLoader)
	switch {
	case err != nil && errors.Is(err, otter.ErrNotFound):
		// span.RecordError(err)
		// span.SetStatus(codes.Error, err.Error())
		return nil, fmt.Errorf("get subscription cache: %w", models.ErrNotFound)
	case err != nil:
		// span.RecordError(err)
		// span.SetStatus(codes.Error, err.Error())
		return nil, fmt.Errorf("get subscription cache: %w", err)
	}
	return slices.Collect(maps.Values(results)), nil
}

// LoadSubscriptionsService loads a service that can manipulate subscription objects in the backend store.
func LoadSubscriptionsService(
	ctx context.Context,
	osc *opensearch.Client,
	indexer *bulk.Indexer,
	itemsSvc *ItemService,
	feedsSvc *FeedService,
	usersSvc *UserService,
) (*SubscriptionService, error) {
	if osc == nil {
		return nil, errors.New("no opensearch client")
	}
	if indexer == nil {
		return nil, errors.New("no indexer")
	}
	if itemsSvc == nil {
		return nil, errors.New("no items service")
	}
	if feedsSvc == nil {
		return nil, errors.New("no feeds service")
	}
	if usersSvc == nil {
		return nil, errors.New("no users service")
	}

	return &SubscriptionService{
		Cache: otter.Must(
			&otter.Options[models.UserID, *UserSubscriptions]{
				MaximumSize:      100,
				ExpiryCalculator: otter.ExpiryAccessing[models.UserID, *UserSubscriptions](time.Hour),
			},
		),
		osc:      osc,
		itemsSvc: itemsSvc,
		feedsSvc: feedsSvc,
		usersSvc: usersSvc,
		indexer:  indexer,
		userLoader: otter.LoaderFunc[models.UserID, *UserSubscriptions](
			func(
				ctx context.Context,
				userID models.UserID,
			) (*UserSubscriptions, error) {
				userSubscriptionsCache, err := otter.New(&otter.Options[models.SubscriptionID, *models.Subscription]{
					InitialCapacity: 3000,
					MaximumSize:     3000,
				})
				if err != nil {
					return nil, fmt.Errorf("create subscriptions cache: %w", err)
				}
				start := time.Now()

				resp, err := search.SearchAll(
					ctx,
					osc,
					osc.IndexReadAlias(schema.SubscriptionsIndex),
					3000,
					search.DefaultSearchAllScrollTimeout,
					[]search.QueryOption{search.TermQuery("user_id", userID)},
				)
				if err != nil {
					return nil, fmt.Errorf("search all user subscriptions: %w", err)
				}

				var subscriptions models.Subscriptions
				subscriptions, err = resp.ExtractHits[*models.Subscription]()
				if err != nil {
					return nil, fmt.Errorf("extract user subscriptions: %w", err)
				}

				// Get the feeds associated with the subscriptions.
				feeds, err := feedsSvc.GetFeeds(ctx, subscriptions.GetFeedIDs()...)
				if err != nil {
					return nil, fmt.Errorf("get feeds for subscriptions: %w", err)
				}

				// Load grouped subscriptions into parent.
				for groupSubscription := range slices.Values(subscriptions.FilterByType(models.SubscriptionTypeGroup)) {
					groupSubscription.GroupData.Subscriptions = make(
						[]*models.Subscription,
						0,
						len(groupSubscription.GroupData.Metadata),
					)
					for m := range slices.Values(groupSubscription.GroupData.Metadata) {
						grouped := subscriptions.GetByID(m.SubscriptionID)
						groupSubscription.GroupData.Subscriptions = append(
							groupSubscription.GroupData.Subscriptions,
							grouped,
						)
					}
				}

				for subscription := range slices.Values(subscriptions) {
					// Associated the underlying feed with the subscription.
					subscription.Feed = feeds.FindByID(subscription.GetFeedID())
					// Load into cache.
					userSubscriptionsCache.Set(subscription.GetID(), subscription)
				}

				slogctx.Debug(ctx, "Created subscriptions cache for user.",
					slog.Duration("took", time.Since(start)))

				return &UserSubscriptions{
					Cache:  userSubscriptionsCache,
					userID: userID,
					loader: otter.LoaderFunc[models.SubscriptionID, *models.Subscription](
						func(ctx context.Context, id models.SubscriptionID) (*models.Subscription, error) {
							subscription, err := doc.Get[models.SubscriptionID, *models.Subscription](
								ctx,
								osc.Doc,
								osc.IndexReadAlias(schema.SubscriptionsIndex),
								id,
							)
							if err != nil {
								if apiErr, ok := errors.AsType[*models.APIError](
									err,
								); ok &&
									apiErr.StatusCode == http.StatusNotFound {
									return nil, otter.ErrNotFound
								}
								return nil, fmt.Errorf("get subscriptions: %w", err)
							}

							// Get and set the feed associated with the subscriptions.
							feed, err := feedsSvc.GetFeed(ctx, subscription.GetFeedID())
							if err != nil {
								return nil, fmt.Errorf("get feed for subscriptions: %w", err)
							}
							subscription.Feed = feed

							// For group subscriptions, load the grouped subscriptions.
							if subscription.Type == models.SubscriptionTypeGroup {
								grouped, err := getSubscriptionDocs(
									ctx,
									osc,
									subscription.GroupData.GetGroupedSubscriptionIDs()...)
								if err != nil {
									return nil, fmt.Errorf("get grouped subscriptions: %w", err)
								}
								subscription.GroupData.Subscriptions = grouped
							}
							return subscription, nil
						}),
					bulkLoader: otter.BulkLoaderFunc[models.SubscriptionID, *models.Subscription](
						func(
							ctx context.Context,
							ids []models.SubscriptionID,
						) (map[models.SubscriptionID]*models.Subscription, error) {
							subscriptions, err := getSubscriptionDocs(ctx, osc, ids...)
							if err != nil {
								return nil, fmt.Errorf("get subscriptions: %w", err)
							}

							// Get the feeds associated with the subscriptions.
							feeds, err := feedsSvc.GetFeeds(ctx, subscriptions.GetFeedIDs()...)
							if err != nil {
								return nil, fmt.Errorf("get feed for subscriptions: %w", err)
							}

							results := make(map[models.SubscriptionID]*models.Subscription, len(subscriptions))

							for subscription := range slices.Values(subscriptions) {
								// Associated the feed with the subscription.
								subscription.Feed = feeds.FindByID(subscription.GetFeedID())
								// For group subscriptions, load the grouped subscriptions.
								if subscription.Type == models.SubscriptionTypeGroup {
									grouped, err := getSubscriptionDocs(
										ctx,
										osc,
										subscription.GroupData.GetGroupedSubscriptionIDs()...)
									if err != nil {
										return nil, fmt.Errorf("get grouped subscriptions: %w", err)
									}
									subscription.GroupData.Subscriptions = grouped
								}
								results[subscription.GetID()] = subscription
							}

							return results, nil
						}),
				}, nil
			}),
	}, nil
}

func (s *SubscriptionService) Close() error {
	// The shutdown context must not derive from the (already cancelled) signal context.
	shutdownCtx, cancel := context.WithTimeoutCause(
		context.Background(),
		20*time.Second,
		errors.New("graceful shutdown timeout"),
	)
	shutdownCtx = slogctx.NewCtx(shutdownCtx, slog.Default())
	defer cancel()

	slogctx.Info(shutdownCtx, "Shutting down subscriptions service")

	return s.closer.do(func() error {
		s.Cache.CleanUp()
		return nil
	})
}

// Invalidate will invalidate the cache for the given user. Can be used to force fetching subscriptions from the
// backend.
func (s *SubscriptionService) Invalidate(userID models.UserID) {
	s.Cache.Invalidate(userID)
}

// GetAllSubscriptions returns a [models.Subscriptions] slice of all subscriptions for a user.
func (s *SubscriptionService) GetAllSubscriptions(
	ctx context.Context,
) (models.Subscriptions, error) {

	user := models.UserFromCtx(ctx)
	if user == nil {
		return nil, fmt.Errorf("get user: %w", models.ErrCtxValueNotFound)
	}

	subscriptionsCache, err := s.get(ctx, user.GetID())
	if err != nil && !errors.Is(err, models.ErrNotFound) {
		return nil, fmt.Errorf("get subscription cache for user: %w", err)
	}

	if subscriptionsCache == nil {
		return make(models.Subscriptions, 0), nil
	}

	return slices.Collect(subscriptionsCache.Values()), nil
}

// GetSubscription returns a [*models.Subscription] that matches the given [models.SubscriptionID] for the given user.
func (s *SubscriptionService) GetSubscription(
	ctx context.Context,
	id models.SubscriptionID,
) (*models.Subscription, error) {
	user := models.UserFromCtx(ctx)
	if user == nil {
		return nil, fmt.Errorf("get user: %w", models.ErrCtxValueNotFound)
	}

	subscriptionsCache, err := s.get(ctx, user.GetID())
	if err != nil {
		return nil, fmt.Errorf("get subscription cache for user: %w", err)
	}

	subscription, err := subscriptionsCache.get(ctx, id)
	if err != nil && !errors.Is(err, models.ErrNotFound) {
		return nil, fmt.Errorf("get subscription by id: %w", err)
	}

	return subscription, nil
}

// BulkGetSubscriptions returns a [models.Subscriptions] slice of subscriptions that match the given
// [models.SubscriptionID].
func (s *SubscriptionService) BulkGetSubscriptions(
	ctx context.Context,
	ids ...models.SubscriptionID,
) (models.Subscriptions, error) {
	user := models.UserFromCtx(ctx)
	if user == nil {
		return nil, fmt.Errorf("get user data: %w", models.ErrCtxValueNotFound)
	}

	subscriptionsCache, err := s.get(ctx, user.GetID())
	if err != nil {
		return nil, fmt.Errorf("get subscription cache for user: %w", err)
	}

	subscriptions, err := subscriptionsCache.bulkGet(ctx, ids...)
	if err != nil && !errors.Is(err, models.ErrNotFound) {
		return nil, fmt.Errorf("bulk get subscriptions: %w", err)
	}

	return subscriptions, nil
}

// AddSubscriptions adds the given subscriptions to a user.
func (s *SubscriptionService) AddSubscriptions(
	ctx context.Context,
	newSubscriptions ...*models.Subscription,
) error {
	user := models.UserFromCtx(ctx)
	if user == nil {
		return fmt.Errorf("get user data: %w", models.ErrCtxValueNotFound)
	}
	if err := s.UpdateSubscriptions(ctx, newSubscriptions...); err != nil {
		return fmt.Errorf("update subscriptions: %w", err)
	}
	// Disable onboarding once a subscription has been added.
	if settings := user.GetSettings(); settings.ShowOnboarding {
		settings.ShowOnboarding = false
		// Update the user object.
		if err := s.usersSvc.UpdateUser(ctx, user, map[string]any{
			"settings": settings,
		}); err != nil {
			return fmt.Errorf("update user: %w", err)
		}
	}
	return nil
}

// RemoveSubscriptions removes subscriptions with the given [models.SubscriptionID] from a user.
func (s *SubscriptionService) RemoveSubscriptions(
	ctx context.Context,
	ids ...models.SubscriptionID,
) error {
	user := models.UserFromCtx(ctx)
	if user == nil {
		return fmt.Errorf("get user data: %w", models.ErrCtxValueNotFound)
	}
	if err := doc.DeleteByQuery(ctx, s.osc, s.osc.IndexWriteAlias(schema.SubscriptionsIndex),
		doc.WithDeleteByQuery(
			search.BoolQuery(
				search.WithBoolFilter(
					search.TermQuery("user_id", user.GetID()),
					search.TermsQuery("subscription_id", ids),
				),
			),
		),
	); err != nil {
		return fmt.Errorf("delete by query: %w", err)
	}
	// Remove the subscriptions from the cache.
	if subscriptionsCache, ok := s.GetIfPresent(user.GetID()); ok {
		for id := range slices.Values(ids) {
			subscriptionsCache.Invalidate(id)
		}
	}

	return nil
}

// UpdateSubscriptions will bulk update each given [*models.Subscription].
func (s *SubscriptionService) UpdateSubscriptions(
	ctx context.Context,
	subscriptions ...*models.Subscription,
) error {
	ctx, span := tracer.Start(ctx, "UpdateSubscriptions")
	defer span.End()

	for subscription := range slices.Values(subscriptions) {
		if err := s.indexer.Add(ctx,
			bulk.NewAction(
				bulk.ActionIndex,
				bulk.ToIndex(s.osc.IndexWriteAlias(schema.SubscriptionsIndex)),
				bulk.WithID(subscription.GetID()),
				bulk.WithDoc(subscription),
			)); err != nil {
			return fmt.Errorf("update subscription %s: %w", subscription.GetID(), err)
		}
	}
	if err := s.indexer.Flush(ctx); err != nil {
		return fmt.Errorf("flush updates: %w", err)
	}

	// Update the subscription dynamic info
	if err := s.UpdateSubscriptionDynamicInfo(ctx, subscriptions); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		slogctx.FromCtx(ctx).Warn("Could not update subscription dynamic info.",
			slog.Any("error", err),
		)
	}

	// Update the cached subscriptions.
	user := models.UserFromCtx(ctx)
	if user == nil {
		span.RecordError(models.ErrCtxValueNotFound)
		span.SetStatus(codes.Error, models.ErrCtxValueNotFound.Error())
		return fmt.Errorf("get user data: %w", models.ErrCtxValueNotFound)
	}
	if subscriptionsCache, ok := s.GetIfPresent(user.GetID()); ok {
		for subscription := range slices.Values(subscriptions) {
			subscriptionsCache.Invalidate(subscription.GetID())
			subscriptionsCache.Set(subscription.GetID(), subscription)
		}
	}

	return nil
}

// MarkSubscriptions will mark as appropriate all the given subscriptions. Marking a subscription includes updating the
// subscription data in the user object and clearing any individual item states for a subscription.
func (s *SubscriptionService) MarkSubscriptions(
	ctx context.Context,
	mark models.Mark,
	subscriptionIDs ...models.SubscriptionID,
) error {
	ctx, span := tracer.Start(ctx, "MarkSubscriptions")
	defer span.End()

	user := models.UserFromCtx(ctx)
	if user == nil {
		span.RecordError(models.ErrCtxValueNotFound)
		span.SetStatus(codes.Error, models.ErrCtxValueNotFound.Error())
		return fmt.Errorf("get user data: %w", models.ErrCtxValueNotFound)
	}

	subscriptions, err := s.BulkGetSubscriptions(ctx, subscriptionIDs...)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		return fmt.Errorf("get subscription details: %w", err)
	}

	for subscription := range slices.Values(subscriptions) {
		ctx := slogctx.With(ctx, slog.String("subscription_id", subscription.GetID()))
		if subscription.GetSubscriptionType() == models.SubscriptionTypeGroup {
			if err = s.MarkSubscriptions(
				ctx,
				mark,
				subscription.GroupData.GetGroupedSubscriptionIDs()...); err != nil {
				span.RecordError(err)
				span.SetStatus(codes.Error, err.Error())
				return fmt.Errorf("mark group subscription: %w", err)
			}
		} else {
			subscription.Mark(user, mark)
			if err = s.UpdateSubscriptions(ctx, subscriptions...); err != nil {
				span.RecordError(err)
				span.SetStatus(codes.Error, err.Error())
				return fmt.Errorf("update subscription data: %w", err)
			}
			slogctx.Debug(ctx, "Marked subscription.",
				slog.String("mark", string(mark)),
			)
		}
	}

	return nil
}

func (s *SubscriptionService) MarkArticles(
	ctx context.Context,
	mark models.Mark,
	subscriptionID models.SubscriptionID,
	itemIDs ...models.ItemID,
) error {
	subscription, err := s.GetSubscription(ctx, subscriptionID)
	if err != nil {
		return models.NewAPIError(http.StatusInternalServerError, fmt.Errorf("get subscriptions: %w", err))
	}
	subscription.MarkItems(mark, itemIDs...)
	if err = s.UpdateSubscriptions(ctx, subscription); err != nil {
		return models.NewAPIError(http.StatusInternalServerError, fmt.Errorf("update subscription: %w", err))
	}
	return nil
}

// GetSubscriptionSuggestions returns subscriptions that match the given text. A set of ids can be optionally passed to
// ignore those subscriptions.
func (s *SubscriptionService) GetSubscriptionSuggestions(
	ctx context.Context,
	text string,
	count int,
	ignoredSubscriptions []models.SubscriptionID,
) (models.Subscriptions, error) {
	ctx, span := tracer.Start(ctx, "GetSubscriptionSuggestions")
	defer span.End()

	// Get subscriptions by ID.
	user := models.UserFromCtx(ctx)
	if user == nil {
		return nil, models.NewAPIError(
			http.StatusForbidden,
			fmt.Errorf("get user data: %w", models.ErrCtxValueNotFound),
		)
	}

	// Perform search.
	resp, err := search.Search(ctx, s.osc, s.osc.IndexReadAlias(schema.SubscriptionsIndex),
		search.WithQuery(
			search.BoolQuery(
				search.WithBoolFilter(
					search.TermQuery("user_id", user.GetID()),
				),
				search.WithBoolMust(
					search.SearchAsYouTypeQuery(text, "customisation.nickname"),
				),
				search.WithBoolMustNot(
					search.TermsQuery("subscription_id", ignoredSubscriptions),
				),
			),
		),
		search.WithSort(subscriptionSortOptions(new(models.SortMostRelevant))),
		search.WithSize(count),
	)
	if err != nil {
		return nil, models.NewAPIError(http.StatusInternalServerError, fmt.Errorf("search subscriptions: %w", err))
	}
	subscriptions, _, err := resp.ExtractHits[*models.Subscription]()
	if err != nil {
		return nil, models.NewAPIError(http.StatusInternalServerError, fmt.Errorf("extract subscriptions: %w", err))
	}

	if len(subscriptions) == 0 {
		return nil, fmt.Errorf("search subscriptions: %w", models.ErrNotFound)
	}

	// if err = s.UpdateSubscriptionDynamicInfo(ctx, subscriptions); err != nil {
	// 	return nil, models.NewAPIError(http.StatusInternalServerError, fmt.Errorf("add dynamic info: %w", err))
	// }

	return subscriptions, nil
}

func (s *SubscriptionService) GetSubscriptionCategorySuggestions(
	ctx context.Context,
	feedIDs []models.FeedID,
	excludedCategories []models.Category,
) []models.Category {
	var suggestions []models.Category

	// Get categories from feed sources.
	if feeds, err := s.feedsSvc.GetFeeds(ctx, feedIDs...); err != nil {
		slogctx.FromCtx(ctx).Warn("Unable to get feeds for category suggestions.",
			slog.Any("error", err))
	} else {
		suggestions = feeds.GetCategories()
	}

	// Query items for feeds and append top categories from items.
	topCategoriesQuery := search.BoolQuery(
		search.WithBoolFilter(
			// Must match any of the given feed IDs.
			search.TermsQuery("feed_id", feedIDs),
		),
		search.WithBoolMustNot(
			search.TermsQuery(
				"categories.raw",
				slices.Concat(models.CommonCategoryFilters, excludedCategories),
			),
		),
	)
	if topCategories, resp := s.itemsSvc.GetTopCategoriesForItems(ctx, topCategoriesQuery); resp == nil {
		for c := range slices.Values(topCategories) {
			suggestions = append(suggestions, c.Category)
		}
	}

	slices.Sort(suggestions)
	return slices.Compact(suggestions)
}

// GetLatestArticles will fetch and add the latest articles to the given subscriptions.
func (s *SubscriptionService) GetLatestArticles(
	ctx context.Context,
	view models.View,
	subscriptions models.Subscriptions,
) {
	ctx, span := tracer.Start(ctx, "GetLatestArticles")
	defer span.End()

	// NOTE: there is concurrent access to the subscriptions slice, but each element is sequentially accessed within the
	// goroutines. So this is safe access.

	var wg sync.WaitGroup

	wg.Go(func() {
		// For feed/email subscriptions, get the latest 3 items from each.
		feedSubscriptions := subscriptions.FilterByType(models.SubscriptionTypeFeed)
		emailSubscriptions := subscriptions.FilterByType(models.SubscriptionTypeEmail)
		feedsLatestItems, err := s.getFeedSubscriptionLatestItems(
			ctx,
			3,
			slices.Concat(feedSubscriptions, emailSubscriptions),
			view,
		)
		if err != nil {
			slogctx.FromCtx(ctx).Warn("Unable to retrieve latest items for feed/email subscriptions.",
				slog.Any("error", err),
			)
		}
		for s := range slices.Values(feedSubscriptions) {
			if items, found := feedsLatestItems[s.GetFeedID()]; found {
				articles, err := GenerateArticles(ctx, false, items)
				if err != nil {
					slogctx.Warn(ctx, "Could not generate articles for feed subscription.",
						slog.String("subscription_id", s.GetID()),
						slog.Any("error", err))
					continue
				}
				s.Articles = articles
			}
		}
		for s := range slices.Values(emailSubscriptions) {
			if items, found := feedsLatestItems[s.GetFeedID()]; found {
				articles, err := GenerateArticles(ctx, false, items)
				if err != nil {
					slogctx.Warn(ctx, "Could not generate articles for email subscription.",
						slog.String("subscription_id", s.GetID()),
						slog.Any("error", err))
					continue
				}
				s.Articles = articles
			}
		}
	})

	wg.Go(func() {
		// For group subscriptions, get the latest 3 items across each group's members.
		groupsLatestItems := s.getGroupSubscriptionLatestItems(
			ctx,
			3,
			subscriptions.FilterByType(models.SubscriptionTypeGroup),
			view,
		)
		groupSubscriptions := subscriptions.FilterByType(models.SubscriptionTypeGroup)
		for s := range slices.Values(groupSubscriptions) {
			if items, found := groupsLatestItems[s.GetID()]; found {
				articles, err := GenerateArticles(ctx, false, items)
				if err != nil {
					slogctx.Warn(ctx, "Could not generate articles for group subscription.",
						slog.String("subscription_id", s.GetID()),
						slog.Any("error", err))
					continue
				}
				s.Articles = articles
			}
		}
	})

	wg.Go(func() {
		// For search subscription, run each search and get the top 3 results.
		searchLatestItems, err := s.getSearchSubscriptionLatestItems(
			ctx,
			3,
			subscriptions.FilterByType(models.SubscriptionTypeSearch),
		)
		if err != nil {
			slogctx.FromCtx(ctx).Warn("Unable to retrieve top items for search subscriptions.",
				slog.Any("error", err),
			)
		}
		searchSubscriptions := subscriptions.FilterByType(models.SubscriptionTypeSearch)
		for s := range slices.Values(searchSubscriptions) {
			if items, found := searchLatestItems[s.GetID()]; found {
				articles, err := GenerateArticles(ctx, false, items)
				if err != nil {
					slogctx.Warn(ctx, "Could not generate articles for search subscription.",
						slog.String("subscription_id", s.GetID()),
						slog.Any("error", err))
					continue
				}
				s.Articles = articles
			}
		}
	})

	wg.Wait()
}

// UpdateSubscriptionDynamicInfo adds dynamically generated information (e.g., unread count, stats, etc.) of the subscriptions in the [models.Subscriptions] slice.
// At the least, all subscriptions will have an unread count and last updated info generated. Other stats will also be
// generated if the user has set the display option ShowSubscriptionStats in their account settings.
//
//nolint:gocognit,funlen
func (s *SubscriptionService) UpdateSubscriptionDynamicInfo(
	ctx context.Context,
	subscriptions models.Subscriptions,
) error {
	ctx, span := tracer.Start(ctx, "UpdateSubscriptionDynamicInfo")
	defer span.End()

	// Bail early if given an empty list.
	if len(subscriptions) == 0 {
		return nil
	}

	feedSubscriptions := subscriptions.FilterByType(models.SubscriptionTypeFeed)
	emailSubscriptions := subscriptions.FilterByType(models.SubscriptionTypeEmail)
	groupSubscriptiopns := subscriptions.FilterByType(models.SubscriptionTypeGroup)
	searchSubscriptions := subscriptions.FilterByType(models.SubscriptionTypeSearch)

	user := models.UserFromCtx(ctx)
	if user == nil {
		span.RecordError(models.ErrCtxValueNotFound)
		span.SetStatus(codes.Error, models.ErrCtxValueNotFound.Error())
		return fmt.Errorf("get user data: %w", models.ErrCtxValueNotFound)
	}

	fetchJobs, jobCtx := errgroup.WithContext(ctx)

	// Get unread count per feed.
	unreadCounts := make(map[models.FeedID]int64)
	if len(feedSubscriptions)+len(emailSubscriptions) > 0 {
		fetchJobs.Go(func() error {
			var err error
			unreadCounts, err = s.getSubscriptionUnreadCounts(
				jobCtx,
				slices.Concat(feedSubscriptions, emailSubscriptions),
			)
			if err != nil {
				span.RecordError(err)
				span.SetStatus(codes.Error, err.Error())
				return fmt.Errorf("get unread counts: %w", err)
			}
			return nil
		})
	}

	// For search subscriptions, run queries directly to add unread count and last update.
	if len(searchSubscriptions) > 0 {
		fetchJobs.Go(func() error {
			// Derive from jobCtx so that a failing sibling job cancels these queries too.
			searchJobs, searchCtx := errgroup.WithContext(jobCtx)
			// Bound the fan-out so users with many search subscriptions don't flood OpenSearch.
			searchJobs.SetLimit(min(runtime.GOMAXPROCS(0)*4, 100))
			for subscription := range slices.Values(searchSubscriptions) {
				searchJobs.Go(func() error {
					request := subscription.SearchData.Search
					request.Sort = models.SortNewestFirst
					request.View = models.ViewUnread

					// Get timestamp of latest search result.
					lastUpdate, totalHits, err := s.itemsSvc.getSearchResultsStats(searchCtx, &request)
					if err != nil {
						slogctx.Warn(
							ctx,
							"Could not get search subscription stats",
							slog.String("subscription_id", subscription.GetID()),
							slog.Any("error", err),
						)
					}
					subscription.SetLastUpdate(lastUpdate)
					subscription.SetUnreadCount(int(totalHits))
					return nil
				})
			}
			if err := searchJobs.Wait(); err != nil {
				slogctx.FromCtx(jobCtx).
					Warn("Add subscription dynamic info, could not update all search subscriptions.",
						slog.Any("error", err),
					)
			}
			return nil
		})
	}

	feedIDs := slices.Concat(feedSubscriptions.GetFeedIDs(), emailSubscriptions.GetFeedIDs())
	lastUpdate := make(map[models.FeedID]time.Time)
	avgDailyUpdates := make(map[models.FeedID]float64)
	if len(feedIDs) > 0 {
		// Get last update (latest item timestamp) per feed.
		fetchJobs.Go(func() error {
			var err error
			lastUpdate, err = s.feedsSvc.getFeedLastUpdates(jobCtx, feedIDs...)
			if err != nil {
				return fmt.Errorf("get last update: %w", err)
			}
			return nil
		})

		if user.GetSettings().ShowSubscriptionStats {
			// Get average daily updates per feed
			fetchJobs.Go(func() error {
				var err error
				avgDailyUpdates, err = s.feedsSvc.getFeedAverageDailyUpdates(jobCtx, feedIDs...)
				if err != nil {
					return fmt.Errorf("get average daily updates: %w", err)
				}
				return nil
			})
		}
	}

	if err := fetchJobs.Wait(); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		return fmt.Errorf("add subscription dynamic info: run jobs: %w", err)
	}

	// For feed subscriptions, add stats.
	if len(feedSubscriptions) > 0 {
		for subscription := range slices.Values(feedSubscriptions) {
			subscription.SetUnreadCount(int(unreadCounts[subscription.GetFeedID()]))
			subscription.SetLastUpdate(lastUpdate[subscription.GetFeedID()])
			if user.GetSettings().ShowSubscriptionStats {
				subscription.SetAvgDailyUpdates(avgDailyUpdates[subscription.GetFeedID()])
			}
		}
	}

	// For email subscriptions, add stats.
	if len(emailSubscriptions) > 0 {
		for subscription := range slices.Values(emailSubscriptions) {
			subscription.SetUnreadCount(int(unreadCounts[subscription.GetFeedID()]))
			subscription.SetLastUpdate(lastUpdate[subscription.GetFeedID()])
			if user.GetSettings().ShowSubscriptionStats {
				subscription.SetAvgDailyUpdates(avgDailyUpdates[subscription.GetFeedID()])
			}
		}
	}

	// For group subscriptions, calculate stats from other subscriptions.
	if len(groupSubscriptiopns) > 0 {
		for subscription := range slices.Values(subscriptions.FilterByType(models.SubscriptionTypeGroup)) {
			var unreadCount int
			avgDailyUpdates := make([]float64, 0, len(subscription.GroupData.GetGroupedSubscriptionFeedIDs()))
			lastUpdates := make([]time.Time, 0, len(subscription.GroupData.GetGroupedSubscriptionFeedIDs()))
			// Get the avg daily updates and last update for each subscription in the group.
			allSubscriptions := models.SubscriptionsFromCtx(ctx)
			if len(allSubscriptions) == 0 {
				span.RecordError(models.ErrCtxValueNotFound)
				span.SetStatus(codes.Error, models.ErrCtxValueNotFound.Error())
				return fmt.Errorf("get user subscriptions: %w", models.ErrCtxValueNotFound)
			}
			groupedSubscriptions := allSubscriptions.FilterByIDs(subscription.GroupData.GetGroupedSubscriptionIDs()...)
			for groupedSubscription := range slices.Values(groupedSubscriptions) {
				// Collate statistics from child subscription.
				if user.GetSettings().ShowSubscriptionStats {
					avgDailyUpdates = append(avgDailyUpdates, groupedSubscription.GetAvgDailyUpdates())
				}
				unreadCount += groupedSubscription.GetUnreadCount()
				lastUpdates = append(lastUpdates, groupedSubscription.GetLastUpdate())
			}
			if user.GetSettings().ShowSubscriptionStats && len(avgDailyUpdates) > 0 {
				// Use the highest avg daily updates as the avg daily updates of the group.
				maxAvgDailyUpdates := avgDailyUpdates[0]
				for _, updates := range avgDailyUpdates[1:] {
					if updates > maxAvgDailyUpdates {
						maxAvgDailyUpdates = updates
					}
				}
				subscription.SetAvgDailyUpdates(maxAvgDailyUpdates)
			}
			// Unread count is total unread count from all subscriptions in the group.
			subscription.SetUnreadCount(unreadCount)
			// LastUpdate is the timestamp of the most recent update across all subscriptions in the group.
			if len(lastUpdates) > 0 {
				maxLastUpdate := lastUpdates[0]
				for _, update := range lastUpdates[1:] {
					if update.After(maxLastUpdate) {
						maxLastUpdate = update
					}
				}
				subscription.SetLastUpdate(maxLastUpdate)
			}
		}
	}

	return nil
}

// getFeedSubscriptionLatestItems fetches the latest items for subscriptions. This is a wrapper around GetFeedLatestItems
// that adds an extra filter clause to the search to return items that match the view status (i.e., read/unread).
func (s *SubscriptionService) getFeedSubscriptionLatestItems(
	ctx context.Context,
	count int,
	subscriptions models.Subscriptions,
	view models.View,
) (map[models.FeedID]models.Items, error) {
	ctx, span := tracer.Start(ctx, "getFeedSubscriptionLatestItems")
	defer span.End()

	user := models.UserFromCtx(ctx)
	if user == nil {
		span.RecordError(models.ErrCtxValueNotFound)
		span.SetStatus(codes.Error, models.ErrCtxValueNotFound.Error())
		return nil, fmt.Errorf("get user: %w", models.ErrCtxValueNotFound)
	}

	// Get all Feed IDs.
	feedIDs := subscriptions.GetFeedIDs()

	// globalFilters filter out results before aggregations.
	globalFilters := []search.QueryOption{
		search.TermsQuery("feed_id", feedIDs),
		search.BoolQuery(ArticleFiltersQueryClause(user.GetSettings().GlobalFilters)),
	}

	// Build queries for the filter buckets aggregation.
	subscriptionFilters := make(map[string]search.QueryOption)
	for subscription := range slices.Values(subscriptions) {
		switch view {
		case models.ViewAll:
			subscriptionFilters[subscription.GetFeedID()] = AllItemsForSubscriptionClause(
				subscription,
				user.GetMaxHistory(),
			)
		case models.ViewRead:
			subscriptionFilters[subscription.GetFeedID()] = ReadItemsForSubscriptionClause(
				subscription,
				user.GetMaxHistory(),
			)
		case models.ViewUnread:
			fallthrough
		default:
			subscriptionFilters[subscription.GetFeedID()] = UnreadItemsForSubscriptionClause(
				subscription,
				user.GetMaxHistory(),
			)
		}
	}

	resp, err := search.Search(ctx, s.osc, s.osc.IndexReadAlias(schema.ItemsIndex),
		search.WithQuery(
			search.BoolQuery(
				search.WithBoolFilter(globalFilters...),
			),
		),
		search.WithAggregation(
			"feed",
			search.FiltersAggregation(
				search.WithFiltersAggregationFilters(subscriptionFilters),
			),
			search.WithChildAggregation(
				"latest_items",
				search.TopHitsAggregation(
					search.WithTopHitsAggregationSize(count),
					search.WithTopHitsAggregationSort(
						ItemSortCombinations(new(models.SortNewestFirst))),
				),
			),
		),
		search.WithSize(0),
		search.WithSort(search.NewSortOptions(search.WithSortField("_doc"))),
		search.WithTrackTotalHits(false),
		search.WithTrackScores(false),
	)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		return nil, fmt.Errorf("fetch latest articles: %w", err)
	}
	// Extract the feed aggregation. We need to use a custom type as we cannot access nested aggregations from the typed
	// API at the moment.
	type latestItemsAggs struct {
		Aggregations struct {
			Feed struct {
				Buckets map[string]struct {
					DocCount    int `json:"doc_count"`
					LatestItems struct {
						Hits struct {
							Hits []struct {
								ID     string          `json:"_id"`
								Source json.RawMessage `json:"_source"`
							} `json:"hits"`
						} `json:"hits"`
					} `json:"latest_items"`
				} `json:"buckets"`
			} `json:"feed"`
		} `json:"aggregations"`
	}
	var latestItemsResults latestItemsAggs
	if err := json.NewDecoder(resp.RawBody()).Decode(&latestItemsResults); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		return nil, fmt.Errorf("extract aggregation results: %w", err)
	}

	latestItems := make(map[models.FeedID]models.Items)
	for feedID, hits := range latestItemsResults.Aggregations.Feed.Buckets {
		if feedID == "" {
			continue
		}
		// Get the subscription with this feedID.
		if !slices.Contains(feedIDs, feedID) {
			slogctx.FromCtx(ctx).
				Warn("Could not match feed in aggregation result to a subscription.",
					slog.String("feed_id", feedID),
				)
			continue
		}
		var (
			items models.Items
		)
		// Extract the latest items.
		//
		// * Note that the "latest_items" aggregation applies _source filtering,
		// * so only the given fields will be populated in the models.Item object.
		// Loop through the hits, extracting the source into the required type.
		for hit := range slices.Values(hits.LatestItems.Hits.Hits) {
			source, err := opensearch.ExtractSource[*models.Item](hit.Source)
			if err != nil {
				slogctx.Warn(
					ctx,
					"Could not extract latest item.",
					slog.String("feed_id", feedID),
					slog.Any("error", err),
				)
				continue
			}
			items = append(items, source)
		}
		// Ensure proper sorting.
		items = items.SortByTimestamp()
		latestItems[feedID] = items
	}

	return latestItems, nil
}

// getGroupSubscriptionLatestItems will return a map of latest items per subscription for the given group subscriptions.
func (s *SubscriptionService) getGroupSubscriptionLatestItems(
	ctx context.Context,
	count int,
	subscriptions models.Subscriptions,
	view models.View,
) map[models.SubscriptionID]models.Items {
	ctx, span := tracer.Start(ctx, "getSearchSubscriptionLatestItems")
	defer span.End()

	groupLatestItems := make(map[models.SubscriptionID]models.Items)
	var (
		wg sync.WaitGroup
		mu sync.Mutex
	)
	for subscription := range slices.Values(subscriptions) {
		wg.Go(func() {
			// Get details of all subscriptions that comprise the group.
			allSubscriptions := models.SubscriptionsFromCtx(ctx)
			if len(allSubscriptions) == 0 {
				slogctx.Warn(ctx, "Could not retrieve user subscriptions from context.")
				return
			}
			childSubscriptions := allSubscriptions.FilterByIDs(subscription.GroupData.GetGroupedSubscriptionIDs()...)
			if len(childSubscriptions) == 0 {
				slogctx.Warn(ctx, "Could not retrieve grouped subscriptions.")
				return
			}
			// Get latest items for these subscriptions.
			latestItems, err := s.getFeedSubscriptionLatestItems(ctx, count, childSubscriptions, view)
			// latestItems, err := getFeedSubscriptionLatestItems(ctx, childSubscriptions, filters)
			if err != nil {
				slogctx.FromCtx(ctx).Warn("Unable to get latest items for group subscription.",
					slog.Any("error", err),
				)
				return
			}
			// Concat all items from all subscriptions into the group subscription items list.
			for _, items := range latestItems {
				mu.Lock()
				groupLatestItems[subscription.GetID()] = slices.Concat(groupLatestItems[subscription.GetID()], items)
				// Sort the combined items list.
				groupLatestItems[subscription.GetID()].SortByTimestamp()
				// Truncate the list to the first 3 items if greater than 3.
				if len(groupLatestItems[subscription.GetID()]) > 3 {
					groupLatestItems[subscription.GetID()] = groupLatestItems[subscription.GetID()][:3]
				}
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	return groupLatestItems
}

// getSearchSubscriptionLatestItems will return a map of latest items per subscription for the given search
// subscriptions.
func (s *SubscriptionService) getSearchSubscriptionLatestItems(
	ctx context.Context,
	size int,
	subscriptions models.Subscriptions,
) (map[models.SubscriptionID]models.Items, error) {
	ctx, span := tracer.Start(ctx, "getSearchSubscriptionLatestItems")
	defer span.End()

	user := models.UserFromCtx(ctx)
	if user == nil {
		span.RecordError(models.ErrCtxValueNotFound)
		span.SetStatus(codes.Error, models.ErrCtxValueNotFound.Error())
		return nil, fmt.Errorf("%w: could not find user", models.ErrCtxValueNotFound)
	}

	searchTopItems := make(map[models.SubscriptionID]models.Items)
	var (
		wg sync.WaitGroup
		mu sync.Mutex
	)

	for subscription := range slices.Values(subscriptions) {
		wg.Go(func() {
			request := subscription.SearchData.Search
			request.Size = &size
			request.Sort = models.SortNewestFirst
			items, _, err := s.itemsSvc.RetrieveItems(ctx, &request)
			if err != nil && !errors.Is(err, models.ErrNotFound) {
				slogctx.FromCtx(ctx).Warn("Get search results for search subscription failed.",
					slog.String("subscription_id", subscription.GetID()),
					slog.Any("error", err),
				)
				return
			}
			// Add to the subscription top items.
			mu.Lock()
			searchTopItems[subscription.GetID()] = items
			mu.Unlock()
		})
	}
	wg.Wait()
	return searchTopItems, nil
}

func (s *SubscriptionService) getSubscriptionUnreadCounts(
	ctx context.Context,
	subscriptions models.Subscriptions,
) (map[models.FeedID]int64, error) {
	ctx, span := tracer.Start(ctx, "getSubscriptionUnreadCounts")
	defer span.End()

	// Retrieve user object.
	user := models.UserFromCtx(ctx)
	if user == nil {
		span.RecordError(models.ErrCtxValueNotFound)
		span.SetStatus(codes.Error, models.ErrCtxValueNotFound.Error())
		return nil, fmt.Errorf("get user data: %w", models.ErrCtxValueNotFound)
	}

	// Filter based on read/unread/all.
	grouped := make(map[time.Time]models.Subscriptions)
	filtered := make(models.Subscriptions, 0)
	for subscription := range slices.Values(subscriptions) {
		// Ignore subscriptions that aren't based on a feed object.
		if subscription.GetFeedID() == "" {
			continue
		}
		if filters := subscription.GetArticleFilters(); filters != nil && !filters.IsEmpty() {
			// Record subscriptions with article filters.
			filtered = append(filtered, subscription)
		} else {
			// Group subscriptions by the 5m window in which they were marked read.
			tsIdx := roundDownTo5Min(subscription.GetMarkedReadAt())
			g := grouped[tsIdx]
			g = append(g, subscription)
			grouped[tsIdx] = g
		}
	}

	// Generate filter clauses for the grouped subscriptions.
	groupedFilters := make(map[string]search.QueryOption)
	var maxSize int
	for k, v := range grouped {
		if len(v) > maxSize {
			maxSize = len(v)
		}
		readItems := make([]models.ItemID, 0)
		unreadItems := make([]models.ItemID, 0)
		for s := range slices.Values(v) {
			readItems = append(readItems, s.GetReadItems()...)
			unreadItems = append(readItems, s.GetUnreadItems()...)
		}

		since := mostRecent(k, user.GetMaxHistory()).Format("2006-01-02T15:04:05Z")

		groupedFilters[k.Format(time.DateTime)] = search.BoolQuery(
			search.WithBoolMustNot(
				// Don't include read items.
				search.TermsQuery("item_id", readItems),
			),
			// Include unread items.
			search.WithBoolShould(
				search.TermsQuery("item_id", unreadItems),
			),
			search.WithBoolFilter(
				// Only grouped subscriptions.
				search.TermsQuery("feed_id", v.GetFeedIDs()),
				// Updated/created after timestamp.
				search.BoolQuery(
					search.WithBoolMinimumShouldMatch(1),
					search.WithBoolShould(
						search.SinceQuery("published", since),
						search.SinceQuery("updated", since),
					),
				),
			),
		)
	}
	// Generate filter clauses for the individual subscriptions.
	individualFilters := make(map[string]search.QueryOption)
	for subscription := range slices.Values(filtered) {
		individualFilters[subscription.GetFeedID()] = UnreadItemsForSubscriptionClause(
			subscription,
			user.GetMaxHistory(),
		)
	}

	feedIDs := subscriptions.GetFeedIDs()

	searchOpts := []search.SearchOption{
		search.WithQuery(
			search.BoolQuery(
				search.WithBoolFilter(
					search.TermsQuery("feed_id", feedIDs),
					search.BoolQuery(ArticleFiltersQueryClause(user.GetSettings().GlobalFilters)),
				),
			),
		),
		search.WithSize(0),
		search.WithSort(search.NewSortOptions(search.WithSortField("_doc"))),
		search.WithTrackTotalHits(false),
		search.WithTrackScores(false),
	}

	if len(groupedFilters) > 0 {
		searchOpts = append(searchOpts,
			search.WithAggregation(
				"grouped",
				search.FiltersAggregation(search.WithFiltersAggregationFilters(groupedFilters)),
				search.WithChildAggregation("feed",
					search.TermsAggregation(
						search.WithTermsAggregationField("feed_id"),
						search.WithTermsAggregationSize(maxSize),
					),
				),
			),
		)
	}

	if len(individualFilters) > 0 {
		searchOpts = append(searchOpts,
			search.WithAggregation(
				"individual",
				search.FiltersAggregation(search.WithFiltersAggregationFilters(individualFilters)),
			),
		)
	}

	// Perform aggregation.
	resp, err := search.Search(ctx, s.osc, s.osc.IndexReadAlias(schema.ItemsIndex), searchOpts...)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		return nil, fmt.Errorf("unable to get subscription unread counts: %w", err)
	}

	stats := make(map[models.FeedID]int64)

	if len(individualFilters) > 0 {
		// Process individual subscription aggregations.
		individualResults, err := search.ExtractAggregation[opensearchapi.CommonAggregationsFiltersAggregate](
			"individual",
			resp.Aggregations,
		)
		if err != nil {
			span.RecordError(err)
			span.SetStatus(codes.Error, err.Error())
			return nil, fmt.Errorf("extract aggregation results: %w", err)
		}
		if m, err := individualResults.Buckets.Map(); err != nil {
			span.RecordError(err)
			span.SetStatus(codes.Error, err.Error())
			return nil, fmt.Errorf("extract aggregation results: %w", err)
		} else {
			type docCount struct {
				DocCount int64 `json:"doc_count"`
			}
			for k, v := range m {
				var c docCount
				if err := json.Unmarshal(v, &c); err == nil {
					stats[k] = c.DocCount
				}
			}
		}
	}

	if len(groupedFilters) > 0 {
		// Process grouped subscription aggregations.
		groupedResults, err := search.ExtractAggregation[opensearchapi.CommonAggregationsFiltersAggregate](
			"grouped",
			resp.Aggregations,
		)
		if err != nil {
			span.RecordError(err)
			span.SetStatus(codes.Error, err.Error())
			return nil, fmt.Errorf("extract aggregation results: %w", err)
		}
		if m, err := groupedResults.Buckets.Map(); err != nil {
			span.RecordError(err)
			span.SetStatus(codes.Error, err.Error())
			return nil, fmt.Errorf("extract aggregation results: %w", err)
		} else {
			type counts struct {
				DocCount int `json:"doc_count"`
				Feed     struct {
					DocCountErrorUpperBound int64 `json:"doc_count_error_upper_bound"`
					SumOtherDocCount        int64 `json:"sum_other_doc_count"`
					Buckets                 []struct {
						Key      string `json:"key"`
						DocCount int64  `json:"doc_count"`
					} `json:"buckets"`
				} `json:"feed"`
			}
			for _, v := range m {
				var c counts
				if err := json.Unmarshal(v, &c); err == nil {
					for feed := range slices.Values(c.Feed.Buckets) {
						stats[feed.Key] = feed.DocCount
					}
				}
			}
		}
	}

	return stats, nil
}

// NewFeedSubscription creates a new subscription for a feed with any user customisations given.
func NewFeedSubscription(
	ctx context.Context,
	feed *models.Feed,
	customisation *models.SubscriptionCustomisation,
) (*models.Subscription, error) {
	// Create state based on feed and user data.
	feedSubscription := &models.FeedSubscription{
		FeedID:        feed.GetID(),
		ArticleStates: make(map[models.ItemID]models.ArticleState),
	}

	// Set up subscription customisation.
	if customisation == nil {
		customisation = &models.SubscriptionCustomisation{}
	}
	// Make sure nickname is not empty.
	if customisation.GetNickname() == "" {
		customisation.Nickname = new(feed.GetTitle())
	}
	// Add the feed image if the user has not specified one.
	if customisation.ImageURL == nil && feed.GetImage() != nil {
		customisation.ImageURL = new(feed.GetImage().GetURL())
	}

	// Create the subscription with the feed data and customisations.
	subscription, err := newBaseSubscription(ctx, *customisation, &models.SubscriptionSettings{}, feedSubscription)
	if err != nil {
		return nil, fmt.Errorf("new feed subscription: %w", err)
	}

	// Validate.
	if err := subscription.Validate(); err != nil {
		return nil, fmt.Errorf("new feed subscription: %w", err)
	}

	return subscription, nil
}

func EditFeedSubscription(
	ctx context.Context,
	subscription *models.Subscription,
	edits *models.FeedSubscriptionRequest,
) error {
	// Update customisation.
	subscription.Customisation = *edits.Customisation
	// Update settings.
	if edits.Settings != nil {
		subscription.Settings = *edits.Settings
	}
	// Update article filters.
	if edits.ArticleFilters != nil {
		if subscription.FeedData.ArticleFilters == nil {
			subscription.FeedData.ArticleFilters = &models.ArticleFilters{}
		}
		if edits.ArticleFilters.Text != nil {
			subscription.FeedData.ArticleFilters.Text = edits.ArticleFilters.Text
		}
		if edits.ArticleFilters.Authors != nil {
			subscription.FeedData.ArticleFilters.Authors = edits.ArticleFilters.Authors
		}
		if edits.ArticleFilters.Categories != nil {
			subscription.FeedData.ArticleFilters.Categories = edits.ArticleFilters.Categories
		}
	}

	return nil
}

// NewGroupSubscription creates a GroupSubscription. A GroupSubscription is a kind of meta-subscription that aggregates
// all articles from multiple individual subscriptions into a single custom subscription.
func NewGroupSubscription(ctx context.Context, request *models.GroupSubscriptionRequest) (*models.Subscription, error) {
	// Get user subscriptions. This should always return at least one subscription, otherwise this request is invalid.
	allSubscriptions := models.SubscriptionsFromCtx(ctx)
	if len(allSubscriptions) == 0 {
		return nil, fmt.Errorf("get user subscriptions: %w", models.ErrCtxValueNotFound)
	}
	grouped := allSubscriptions.FilterByIDs(slices.Collect(maps.Keys(request.Subscriptions))...)
	if len(grouped) == 0 {
		return nil, fmt.Errorf("get grouped subscriptions: %w", models.ErrCtxValueNotFound)
	}
	groupSubscription := &models.GroupSubscription{
		Metadata: make([]models.GroupedSubscriptionMetadata, 0, len(grouped)),
	}
	for subscription := range slices.Values(grouped) {
		groupSubscription.Metadata = append(groupSubscription.Metadata, models.GroupedSubscriptionMetadata{
			SubscriptionID: subscription.GetID(),
			FeedID:         subscription.GetFeedID(),
		})
	}

	subscription, err := newBaseSubscription(ctx, *request.Customisation, request.Settings, groupSubscription)
	if err != nil {
		return nil, fmt.Errorf("create subscription: %w", err)
	}
	subscription.Favorite = true
	return subscription, nil
}

func EditGroupSubscription(
	ctx context.Context,
	subscription *models.Subscription,
	edits *models.GroupSubscriptionRequest,
) error {
	// Update customisation.
	subscription.Customisation = *edits.Customisation
	// Update settings.
	if edits.Settings != nil {
		subscription.Settings = *edits.Settings
	}

	// Get user subscriptions. This should always return at least one subscription, otherwise this request is invalid.
	allSubscriptions := models.SubscriptionsFromCtx(ctx)
	if len(allSubscriptions) == 0 {
		return fmt.Errorf("get user subscriptions: %w", models.ErrCtxValueNotFound)
	}
	grouped := allSubscriptions.FilterByIDs(slices.Collect(maps.Keys(edits.Subscriptions))...)
	if len(grouped) == 0 {
		return fmt.Errorf("get grouped subscriptions: %w", models.ErrCtxValueNotFound)
	}

	subscription.GroupData.Subscriptions = grouped
	subscription.GroupData.Metadata = make([]models.GroupedSubscriptionMetadata, 0, len(grouped))
	for groupedSubscription := range slices.Values(grouped) {
		subscription.GroupData.Metadata = append(subscription.GroupData.Metadata, models.GroupedSubscriptionMetadata{
			SubscriptionID: groupedSubscription.GetID(),
			FeedID:         groupedSubscription.GetFeedID(),
		})
	}
	// Update article filters.
	if edits.ArticleFilters != nil {
		if subscription.GroupData.ArticleFilters == nil {
			subscription.GroupData.ArticleFilters = &models.ArticleFilters{}
		}
		if edits.ArticleFilters.Text != nil {
			subscription.GroupData.ArticleFilters.Text = edits.ArticleFilters.Text
		}
		if edits.ArticleFilters.Authors != nil {
			subscription.GroupData.ArticleFilters.Authors = edits.ArticleFilters.Authors
		}
		if edits.ArticleFilters.Categories != nil {
			subscription.GroupData.ArticleFilters.Categories = edits.ArticleFilters.Categories
		}
	}
	return nil
}

// NewSearchSubscription creates a new SearchSubscription. A SearchSubscription collates articles that match a search
// into a single custom subscription.
func NewSearchSubscription(
	ctx context.Context,
	request *models.SearchSubscriptionRequest,
) (*models.Subscription, error) {
	searchSubscription := &models.SearchSubscription{
		Search: request.Search,
	}
	subscription, err := newBaseSubscription(ctx, *request.Customisation, request.Settings, searchSubscription)
	if err != nil {
		return nil, fmt.Errorf("new search subscription: %w", err)
	}
	subscription.Favorite = true
	return subscription, nil
}

func EditSearchSubscription(
	ctx context.Context,
	subscription *models.Subscription,
	edits *models.SearchSubscriptionRequest,
) error {
	// Update customisation.
	subscription.Customisation = *edits.Customisation
	// Update settings.
	if edits.Settings != nil {
		subscription.Settings = *edits.Settings
	}
	// Update search.
	subscription.SearchData.Search = edits.Search
	return nil
}

func NewEmailSubscription(
	ctx context.Context,
	userID models.UserID,
	from *mail.Address,
) (*models.Subscription, error) {
	// Validate sender address.
	if from.Address == "" {
		return nil, fmt.Errorf("%w: blank sender address", validation.ErrInvalid)
	}
	if err := validation.Validate.Var(from.Address, "required,email"); err != nil {
		return nil, fmt.Errorf("%w: sender address: %w", validation.ErrInvalid, err)
	}

	emailSubscription := &models.EmailSubscription{
		EmailSenderID: from.Address,
		ArticleStates: make(map[models.ItemID]models.ArticleState),
	}
	customisation := &models.SubscriptionCustomisation{
		Nickname: new(from.String()),
	}
	settings := &models.SubscriptionSettings{}

	subscription, err := newBaseSubscription(ctx, *customisation, settings, emailSubscription)
	if err != nil {
		return nil, fmt.Errorf("new group subscription: %w", err)
	}

	// Override the default SubscriptionID generation
	subscription.SubscriptionID = "sub_" + strconv.FormatUint(
		xxh3.Hash([]byte(userID+from.Address)),
		10,
	)

	// Generate a "virtual" FeedID.
	subscription.EmailData.FeedID = strings.ReplaceAll(subscription.GetID(), "sub_", "feed_")

	return subscription, nil
}

func EditEmailSubscription(
	ctx context.Context,
	subscription *models.Subscription,
	edits *models.EditEmailSubscriptionRequest,
) error {
	// Update customisation.
	subscription.Customisation = *edits.Customisation
	// Update settings.
	if edits.Settings != nil {
		subscription.Settings = *edits.Settings
	}
	return nil
}

func newBaseSubscription(
	ctx context.Context,
	customisation models.SubscriptionCustomisation,
	settings *models.SubscriptionSettings,
	data any,
) (*models.Subscription, error) {
	user := models.UserFromCtx(ctx)
	if user == nil {
		return nil, fmt.Errorf("get user data: %w", models.ErrCtxValueNotFound)
	}
	ts := time.Now().UTC()
	maxHistory := user.GetMaxHistory()
	subscription := &models.Subscription{
		SubscriptionID: "sub_" + strconv.FormatUint(xxh3.Hash([]byte(user.GetID()+customisation.GetNickname())), 10),
		UserID:         user.GetID(),
		UpdatedAt:      &ts,
		CreatedAt:      ts,
		MarkedReadAt:   &maxHistory,
		Customisation:  customisation,
		Settings:       models.SubscriptionSettings{},
		Favorite:       false,
	}
	if settings != nil {
		subscription.Settings = *settings
	}

	switch typeData := data.(type) {
	case *models.FeedSubscription:
		subscription.Type = models.SubscriptionTypeFeed
		subscription.FeedData = typeData
	case *models.SearchSubscription:
		subscription.Type = models.SubscriptionTypeSearch
		subscription.SearchData = typeData
		subscription.Favorite = true
	case *models.GroupSubscription:
		subscription.Type = models.SubscriptionTypeGroup
		subscription.GroupData = typeData
		subscription.Favorite = true
	case *models.EmailSubscription:
		subscription.Type = models.SubscriptionTypeEmail
		subscription.EmailData = typeData
	default:
		return nil, fmt.Errorf("new subscription: %w", models.ErrInvalidAPIResult)
	}

	return subscription, nil
}

func subscriptionSortOptions(sort *models.Sort) *search.Sorting {
	if sort == nil {
		return search.NewSortOptions(search.WithSortField("_doc"))
	}
	switch *sort {
	case models.SortNewestFirst:
		return search.NewSortOptions(
			search.WithSortField("marked_read_at", search.WithFieldSortOrder(search.SortOrderAsc)),
			search.WithSortField("subscription_id", search.WithFieldSortOrder(search.SortOrderDesc)),
		)
	case models.SortOldestFirst:
		return search.NewSortOptions(
			search.WithSortField("marked_read_at", search.WithFieldSortOrder(search.SortOrderDesc)),
			search.WithSortField("subscription_id", search.WithFieldSortOrder(search.SortOrderDesc)),
		)
	case models.SortMostRelevant:
		return search.NewSortOptions(
			search.WithSortField("_score", search.WithFieldSortOrder(search.SortOrderDesc)),
			search.WithSortField("marked_read_at", search.WithFieldSortOrder(search.SortOrderAsc)),
			search.WithSortField("subscription_id", search.WithFieldSortOrder(search.SortOrderDesc)),
		)
	default:
		return search.NewSortOptions(
			search.WithSortField("_doc"),
		)
	}
}

func getSubscriptionDocs(
	ctx context.Context,
	osc *opensearch.Client,
	ids ...models.SubscriptionID,
) (models.Subscriptions, error) {
	var (
		subscriptions models.Subscriptions
		err           error
	)
	subscriptions, err = doc.GetDocs[models.SubscriptionID, *models.Subscription](
		ctx,
		osc.Doc,
		osc.IndexReadAlias(schema.SubscriptionsIndex),
		ids...)
	if err != nil {
		return nil, fmt.Errorf("get grouped subscriptions: %w", err)
	}
	return subscriptions, nil
}
