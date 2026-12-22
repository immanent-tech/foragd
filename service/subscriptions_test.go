/*
 * Copyright (c) 2026 Immanent Tech
 * SPDX-License-Identifier: AGPL-3.0-or-later
 */

package service

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"testing"
	"time"

	"github.com/go-resty/resty/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/immanent-tech/foragd/models"
	"github.com/immanent-tech/foragd/providers/opensearch"
	"github.com/immanent-tech/foragd/providers/opensearch/bulk"
	osdk "github.com/opensearch-project/opensearch-go/v5"
	"github.com/opensearch-project/opensearch-go/v5/opensearchapi"
)

func TestMain(m *testing.M) {
	// base/config.LoadAppConfig — used by the items service's articles cache — validates these.
	mustSetenv("APP_NAME", "foragd")
	mustSetenv("APP_ID", "foragd-test")
	mustSetenv("APP_BASEURL", "http://localhost:8080")

	// LoadItemsService opens the articles dir cache at deployments/articles, relative to
	// the package directory (go test runs with the CWD set to the package directory).
	_, statErr := os.Stat("deployments")
	createdDeployments := os.IsNotExist(statErr)

	_, statErr = os.Stat("deployments/articles")
	createdArticles := os.IsNotExist(statErr)

	if createdArticles {
		if err := os.MkdirAll("deployments/articles", 0o755); err != nil {
			fmt.Fprintf(os.Stderr, "test setup: create deployments/articles: %v\n", err)
			os.Exit(1)
		}
	}

	code := m.Run()

	if createdArticles {
		_ = os.RemoveAll("deployments/articles")
	}
	if createdDeployments {
		_ = os.RemoveAll("deployments")
	}

	os.Exit(code)
}

func mustSetenv(key, value string) {
	if err := os.Setenv(key, value); err != nil {
		fmt.Fprintf(os.Stderr, "test setup: setenv %s: %v\n", key, err)
		os.Exit(1)
	}
}

// newTestSubscriptionService wires a real SubscriptionService (with its real items,
// feeds and users service collaborators) against an in-memory fake OpenSearch cluster.
// The fake is injected as the client's HTTP transport, so no production code is
// modified and no cluster is required.
func newTestSubscriptionService(t *testing.T) (*SubscriptionService, *fakeOpenSearch) {
	t.Helper()

	fake := newFakeOpenSearch()

	// Disable node discovery entirely: the fake only speaks the document APIs.
	noDiscovery := false
	apiClient, err := opensearchapi.NewClient(opensearchapi.Config{
		Client: osdk.Config{
			Addresses:             []string{"http://opensearch.invalid:9200"},
			Transport:             fake,
			DisableRetry:          true,
			DiscoverNodesOnStart:  &noDiscovery,
			DiscoverNodesInterval: -1,
		},
	})
	require.NoError(t, err, "create opensearch api client")
	t.Cleanup(func() { _ = apiClient.Close() })

	osc := &opensearch.Client{Client: apiClient}

	indexer, err := bulk.New(osc)
	require.NoError(t, err, "create bulk indexer")

	httpClient := resty.New()

	ctx := context.Background()

	itemsSvc, err := LoadItemsService(ctx, osc, indexer, httpClient)
	require.NoError(t, err, "load items service")
	t.Cleanup(func() { _ = itemsSvc.Close() })

	feedsSvc, err := LoadFeedsService(ctx, osc, indexer, httpClient, itemsSvc)
	require.NoError(t, err, "load feeds service")
	t.Cleanup(func() { _ = feedsSvc.Close() })

	usersSvc, err := LoadUsersService(ctx, osc)
	require.NoError(t, err, "load users service")
	t.Cleanup(func() { _ = usersSvc.Close() })

	subsSvc, err := LoadSubscriptionsService(ctx, osc, indexer, itemsSvc, feedsSvc, usersSvc)
	require.NoError(t, err, "load subscriptions service")
	t.Cleanup(func() { _ = subsSvc.Close() })

	return subsSvc, fake
}

func testUserCtx(userID models.UserID) context.Context {
	return models.UserToCtx(context.Background(), &models.User{
		UserID:    userID,
		CreatedAt: time.Now().UTC(),
	})
}

func seedTestFeed(t *testing.T, fake *fakeOpenSearch, id models.FeedID) *models.Feed {
	t.Helper()

	feed := &models.Feed{
		FeedID:      id,
		CreatedAt:   time.Now().UTC(),
		FetchMethod: models.FeedFetchMethodDirect,
		Domain:      "example.com",
	}
	fake.seed(t, "feeds", string(id), feed)
	return feed
}

func seedTestSubscription(t *testing.T, fake *fakeOpenSearch, id models.SubscriptionID, userID models.UserID, feedID models.FeedID) *models.Subscription {
	t.Helper()

	now := time.Now().UTC()
	sub := &models.Subscription{
		SubscriptionID: id,
		UserID:         userID,
		Type:           models.SubscriptionTypeFeed,
		CreatedAt:      now,
		FeedData: &models.FeedSubscription{
			FeedID:        feedID,
			ArticleStates: make(map[models.ItemID]models.ArticleState),
		},
		MarkedReadAt: &now,
	}
	fake.seed(t, "subscriptions", string(id), sub)
	return sub
}

func TestSubscriptionService_GetAllSubscriptions(t *testing.T) {
	subsSvc, fake := newTestSubscriptionService(t)

	seedTestFeed(t, fake, "feed_1")
	seedTestSubscription(t, fake, "sub_1", "user_1", "feed_1")
	seedTestSubscription(t, fake, "sub_2", "user_1", "feed_1")
	seedTestSubscription(t, fake, "sub_3", "user_2", "feed_1")

	t.Run("returns only the user's subscriptions with feeds attached", func(t *testing.T) {
		subscriptions, err := subsSvc.GetAllSubscriptions(testUserCtx("user_1"))
		require.NoError(t, err)
		require.Len(t, subscriptions, 2)

		var ids []models.SubscriptionID
		for _, subscription := range subscriptions {
			ids = append(ids, subscription.GetID())
			require.NotNil(t, subscription.Feed, "subscription %s should have its feed attached", subscription.GetID())
			assert.Equal(t, models.FeedID("feed_1"), subscription.Feed.GetID())
		}
		assert.ElementsMatch(t, []models.SubscriptionID{"sub_1", "sub_2"}, ids)
	})

	t.Run("isolates users", func(t *testing.T) {
		subscriptions, err := subsSvc.GetAllSubscriptions(testUserCtx("user_2"))
		require.NoError(t, err)
		require.Len(t, subscriptions, 1)
		assert.Equal(t, models.SubscriptionID("sub_3"), subscriptions[0].GetID())
	})

	t.Run("uses a per-user search, scroll and a feed mget", func(t *testing.T) {
		paths := fake.requestPaths()
		assert.Contains(t, paths, http.MethodPost+" /subscriptions__ro/_search")
		assert.Contains(t, paths, http.MethodPost+" /_search/scroll")
		assert.Contains(t, paths, http.MethodPost+" /feeds__ro/_mget")

		// The search must be filtered by the requesting user.
		var searchBodies [][]byte
		for _, r := range fake.recordedRequests() {
			if r.Path == "/subscriptions__ro/_search" {
				searchBodies = append(searchBodies, r.Body)
			}
		}
		require.NotEmpty(t, searchBodies)
		assert.Contains(t, string(searchBodies[0]), `"user_id"`)
		assert.Contains(t, string(searchBodies[0]), `"user_1"`)
	})
}

func TestSubscriptionService_GetSubscription(t *testing.T) {
	subsSvc, fake := newTestSubscriptionService(t)

	seedTestFeed(t, fake, "feed_1")
	seedTestSubscription(t, fake, "sub_1", "user_1", "feed_1")

	t.Run("found", func(t *testing.T) {
		subscription, err := subsSvc.GetSubscription(testUserCtx("user_1"), "sub_1")
		require.NoError(t, err)
		require.NotNil(t, subscription)
		assert.Equal(t, models.SubscriptionID("sub_1"), subscription.GetID())
		require.NotNil(t, subscription.Feed)
		assert.Equal(t, models.FeedID("feed_1"), subscription.Feed.GetID())
	})

	t.Run("missing returns nil without an error", func(t *testing.T) {
		// The loader turns the 404 into otter.ErrNotFound, which GetSubscription
		// swallows: a missing subscription is not an error.
		subscription, err := subsSvc.GetSubscription(testUserCtx("user_1"), "sub_missing")
		require.NoError(t, err)
		assert.Nil(t, subscription)
	})
}

func TestSubscriptionService_BulkGetSubscriptions(t *testing.T) {
	subsSvc, fake := newTestSubscriptionService(t)

	seedTestFeed(t, fake, "feed_1")
	seedTestSubscription(t, fake, "sub_1", "user_1", "feed_1")
	seedTestSubscription(t, fake, "sub_2", "user_1", "feed_1")

	subscriptions, err := subsSvc.BulkGetSubscriptions(testUserCtx("user_1"), "sub_1", "sub_2")
	require.NoError(t, err)
	require.Len(t, subscriptions, 2)

	var ids []models.SubscriptionID
	for _, subscription := range subscriptions {
		ids = append(ids, subscription.GetID())
	}
	assert.ElementsMatch(t, []models.SubscriptionID{"sub_1", "sub_2"}, ids)
}

func TestSubscriptionService_UpdateSubscriptions(t *testing.T) {
	subsSvc, fake := newTestSubscriptionService(t)

	seedTestFeed(t, fake, "feed_1")

	ctx := testUserCtx("user_1")

	// Prime the per-user cache so the write path has something to update.
	_, err := subsSvc.GetAllSubscriptions(ctx)
	require.NoError(t, err)

	newSub := &models.Subscription{
		SubscriptionID: "sub_new",
		UserID:         "user_1",
		Type:           models.SubscriptionTypeFeed,
		CreatedAt:      time.Now().UTC(),
		FeedData: &models.FeedSubscription{
			FeedID:        "feed_1",
			ArticleStates: make(map[models.ItemID]models.ArticleState),
		},
	}

	// The dynamic info refresh (unread counts, feed last updates) fails against the
	// fake because it returns no aggregations; that is warn-only and must not fail
	// the write.
	require.NoError(t, subsSvc.UpdateSubscriptions(ctx, newSub))

	t.Run("document was bulk indexed", func(t *testing.T) {
		_, ok := fake.getDoc("subscriptions", "sub_new")
		assert.True(t, ok, "subscription should exist in the fake store")
		assert.Contains(t, fake.requestPaths(), http.MethodPost+" /_bulk")
	})

	t.Run("cache was updated", func(t *testing.T) {
		subscription, err := subsSvc.GetSubscription(ctx, "sub_new")
		require.NoError(t, err)
		require.NotNil(t, subscription)
		assert.Equal(t, models.SubscriptionID("sub_new"), subscription.GetID())
	})
}

func TestSubscriptionService_RemoveSubscriptions(t *testing.T) {
	subsSvc, fake := newTestSubscriptionService(t)

	seedTestFeed(t, fake, "feed_1")
	seedTestSubscription(t, fake, "sub_1", "user_1", "feed_1")
	seedTestSubscription(t, fake, "sub_2", "user_1", "feed_1")
	seedTestSubscription(t, fake, "sub_3", "user_2", "feed_1")

	ctx := testUserCtx("user_1")

	subscriptions, err := subsSvc.GetAllSubscriptions(ctx)
	require.NoError(t, err)
	require.Len(t, subscriptions, 2)

	require.NoError(t, subsSvc.RemoveSubscriptions(ctx, "sub_1"))

	t.Run("delete by query removed only the requested document", func(t *testing.T) {
		_, ok := fake.getDoc("subscriptions", "sub_1")
		assert.False(t, ok, "sub_1 should be deleted")

		_, ok = fake.getDoc("subscriptions", "sub_2")
		assert.True(t, ok, "sub_2 should remain")

		_, ok = fake.getDoc("subscriptions", "sub_3")
		assert.True(t, ok, "other users' subscriptions must not be touched")

		assert.Contains(t, fake.requestPaths(), http.MethodPost+" /subscriptions__rw/_delete_by_query")
	})

	t.Run("cache was invalidated", func(t *testing.T) {
		subscriptions, err := subsSvc.GetAllSubscriptions(ctx)
		require.NoError(t, err)
		require.Len(t, subscriptions, 1)
		assert.Equal(t, models.SubscriptionID("sub_2"), subscriptions[0].GetID())

		subscription, err := subsSvc.GetSubscription(ctx, "sub_1")
		require.NoError(t, err)
		assert.Nil(t, subscription, "the deleted subscription should no longer resolve")
	})
}

func TestSubscriptionService_RequiresUserInContext(t *testing.T) {
	subsSvc, _ := newTestSubscriptionService(t)

	ctx := context.Background()

	t.Run("get all", func(t *testing.T) {
		_, err := subsSvc.GetAllSubscriptions(ctx)
		require.ErrorIs(t, err, models.ErrCtxValueNotFound)
	})

	t.Run("get one", func(t *testing.T) {
		_, err := subsSvc.GetSubscription(ctx, "sub_1")
		require.ErrorIs(t, err, models.ErrCtxValueNotFound)
	})

	t.Run("bulk get", func(t *testing.T) {
		_, err := subsSvc.BulkGetSubscriptions(ctx, "sub_1")
		require.ErrorIs(t, err, models.ErrCtxValueNotFound)
	})

	t.Run("update", func(t *testing.T) {
		err := subsSvc.UpdateSubscriptions(ctx)
		require.ErrorIs(t, err, models.ErrCtxValueNotFound)
	})

	t.Run("remove", func(t *testing.T) {
		err := subsSvc.RemoveSubscriptions(ctx)
		require.ErrorIs(t, err, models.ErrCtxValueNotFound)
	})
}