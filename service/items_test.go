/*
 * Copyright (c) 2026 Immanent Tech
 * SPDX-License-Identifier: AGPL-3.0-or-later
 */

package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/go-resty/resty/v2"
	"github.com/maypok86/otter/v2"
	"github.com/opensearch-project/opensearch-go/v5/opensearchapi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/immanent-tech/go-base/pkg/htmlx"
	"github.com/immanent-tech/go-base/pkg/zyte"

	"github.com/immanent-tech/foragd/models"
	"github.com/immanent-tech/foragd/providers/opensearch/bulk"
	"github.com/immanent-tech/foragd/providers/opensearch/search"
)

// newTestItemService wires a real ItemService against an in-memory fake OpenSearch
// cluster (injected as the client's HTTP transport) so no cluster is required.
func newTestItemService(t *testing.T) (*ItemService, *fakeOpenSearch) {
	t.Helper()

	fake := newFakeOpenSearch()
	osc := newFakeOpenSearchClient(t, fake)

	indexer, err := bulk.New(osc)
	require.NoError(t, err, "create bulk indexer")
	t.Cleanup(func() { _ = indexer.Close(context.Background()) })

	httpClient := resty.New()

	svc, err := LoadItemsService(context.Background(), osc, indexer, httpClient)
	require.NoError(t, err, "load items service")
	t.Cleanup(func() { _ = svc.Close() })

	return svc, fake
}

// buildTestItem constructs a models.Item with all required fields populated.
func buildTestItem(id models.ItemID, mutate ...func(*models.Item)) *models.Item {
	item := &models.Item{
		ItemID:    id,
		FeedID:    "feed_1",
		FeedTitle: "Test Feed",
		Timestamp: time.Now().UTC(),
		Title:     "Title " + id,
		URL:       "https://example.com/" + id,
	}
	for _, fn := range mutate {
		fn(item)
	}
	return item
}

// seedTestItem stores an item doc under the items index in the fake cluster.
func seedTestItem(t *testing.T, fake *fakeOpenSearch, item *models.Item) {
	t.Helper()
	fake.seed(t, "items", string(item.GetID()), item)
}

func countMGetRequests(fake *fakeOpenSearch) int {
	count := 0
	for _, p := range fake.requestPaths() {
		if strings.Contains(p, "/_mget") {
			count++
		}
	}
	return count
}

// buildTestFeed constructs a models.Feed suitable for enrichment tests.
func buildTestFeed(id models.FeedID, mutate ...func(*models.Feed)) *models.Feed {
	feed := &models.Feed{
		FeedID:      id,
		Title:       "Feed " + string(id),
		SourceURLs:  []models.URL{"https://example.com/feed.xml"},
		Published:   time.Now().UTC(),
		LastFetched: time.Now().UTC(),
	}
	for _, fn := range mutate {
		fn(feed)
	}
	return feed
}

// applyQueryOptions applies each QueryOption to a fresh query container and returns
// the marshalled JSON of each, for content assertions.
func applyQueryOptions(t *testing.T, opts []search.QueryOption) []string {
	t.Helper()

	jsons := make([]string, 0, len(opts))
	for _, opt := range opts {
		container := &opensearchapi.CommonQueryDSLQueryContainer{}
		opt(container)
		data, err := json.Marshal(container)
		require.NoError(t, err, "marshal query container")
		jsons = append(jsons, string(data))
	}
	return jsons
}

func buildTestSubscription(
	id models.SubscriptionID,
	feedID models.FeedID,
	states map[models.ItemID]models.ArticleState,
	markedReadAt *time.Time,
	filters *models.ArticleFilters,
) *models.Subscription {
	return &models.Subscription{
		SubscriptionID: id,
		Type:           models.SubscriptionTypeFeed,
		FeedData: &models.FeedSubscription{
			FeedID:         feedID,
			ArticleStates:  states,
			ArticleFilters: filters,
		},
		MarkedReadAt: markedReadAt,
	}
}

func TestLoadItemsService_NilDependencies(t *testing.T) {
	ctx := context.Background()
	fake := newFakeOpenSearch()
	osc := newFakeOpenSearchClient(t, fake)
	indexer, err := bulk.New(osc)
	require.NoError(t, err, "create bulk indexer")
	t.Cleanup(func() { _ = indexer.Close(context.Background()) })
	httpClient := resty.New()

	t.Run("nil opensearch client", func(t *testing.T) {
		svc, err := LoadItemsService(ctx, nil, indexer, httpClient)
		require.Error(t, err)
		assert.Nil(t, svc)
		assert.ErrorContains(t, err, "no opensearch client")
	})

	t.Run("nil indexer", func(t *testing.T) {
		svc, err := LoadItemsService(ctx, osc, nil, httpClient)
		require.Error(t, err)
		assert.Nil(t, svc)
		assert.ErrorContains(t, err, "no indexer")
	})

	t.Run("nil http client", func(t *testing.T) {
		svc, err := LoadItemsService(ctx, osc, indexer, nil)
		require.Error(t, err)
		assert.Nil(t, svc)
		assert.ErrorContains(t, err, "no http client")
	})
}

func TestItemCacheexpiryCalculator(t *testing.T) {
	ec := &itemCacheexpiryCalculator{}
	var entry otter.Entry[models.ItemID, *models.Item]

	assert.Equal(t, 24*time.Hour, ec.ExpireAfterCreate(entry))
	assert.Equal(t, 24*time.Hour, ec.ExpireAfterUpdate(entry, nil))
	assert.Equal(t, 24*time.Hour, ec.ExpireAfterRead(entry))
}

func TestItemService_GetItems(t *testing.T) {
	svc, fake := newTestItemService(t)
	ctx := context.Background()

	seedTestItem(t, fake, buildTestItem("item_1", func(i *models.Item) { i.Title = "First" }))
	seedTestItem(t, fake, buildTestItem("item_2", func(i *models.Item) { i.Title = "Second" }))

	t.Run("returns seeded items and drops missing ones", func(t *testing.T) {
		items, err := svc.GetItems(ctx, "item_1", "item_2", "item_missing")
		require.NoError(t, err)
		require.Len(t, items, 2)

		byID := items.AsMap()
		require.Contains(t, byID, models.ItemID("item_1"))
		assert.Equal(t, "First", byID["item_1"].GetTitle())
		require.Contains(t, byID, models.ItemID("item_2"))
		assert.Equal(t, "Second", byID["item_2"].GetTitle())
	})

	t.Run("second fetch is served from cache", func(t *testing.T) {
		before := countMGetRequests(fake)

		items, err := svc.GetItems(ctx, "item_1", "item_2")
		require.NoError(t, err)
		assert.Len(t, items, 2)

		assert.Equal(t, before, countMGetRequests(fake), "expected no new _mget requests when served from cache")
	})
}

func TestItemService_AddItems(t *testing.T) {
	svc, fake := newTestItemService(t)
	ctx := context.Background()

	items := models.Items{
		buildTestItem("item_new_1", func(i *models.Item) { i.Title = "New one" }),
		buildTestItem("item_new_2", func(i *models.Item) { i.Title = "New two" }),
	}

	t.Run("stores items in the backend and returns count", func(t *testing.T) {
		count, err := svc.AddItems(ctx, items)
		require.NoError(t, err)
		assert.Equal(t, 2, count)

		for _, item := range items {
			doc, found := fake.getDoc("items", string(item.GetID()))
			assert.True(t, found, "expected item %s stored in fake cluster", item.GetID())
			assert.Contains(t, string(doc), item.GetTitle())
		}
	})

	t.Run("items are cached after add", func(t *testing.T) {
		before := countMGetRequests(fake)

		fetched, err := svc.GetItems(ctx, "item_new_1", "item_new_2")
		require.NoError(t, err)
		require.Len(t, fetched, 2)

		assert.Equal(t, before, countMGetRequests(fake), "expected no new _mget requests when served from cache")
	})

	t.Run("cancelled context returns error", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		count, err := svc.AddItems(ctx, models.Items{buildTestItem("item_cancelled")})
		require.Error(t, err)
		assert.ErrorContains(t, err, "add items cancelled")
		assert.Zero(t, count)
	})
}

func TestItemService_sortItemsByState(t *testing.T) {
	svc, fake := newTestItemService(t)
	ctx := context.Background()

	// item_existing is already stored, unchanged.
	seedTestItem(t, fake, buildTestItem("item_existing", func(i *models.Item) {
		i.Title = "Existing title"
		i.Description = new("Existing description")
	}))
	// item_changed is already stored, but the incoming version differs.
	seedTestItem(t, fake, buildTestItem("item_changed", func(i *models.Item) {
		i.Title = "Old title"
	}))

	incoming := models.Items{
		buildTestItem("item_existing", func(i *models.Item) {
			i.Title = "Existing title"
			i.Description = new("Existing description")
		}),
		buildTestItem("item_changed", func(i *models.Item) {
			i.Title = "New title"
		}),
		buildTestItem("item_brand_new"),
	}

	changes := svc.sortItemsByState(ctx, incoming)

	require.Len(t, changes.Unchanged, 1)
	assert.Equal(t, models.ItemID("item_existing"), changes.Unchanged[0].GetID())

	require.Len(t, changes.Updated, 1)
	assert.Equal(t, models.ItemID("item_changed"), changes.Updated[0].GetID())

	require.Len(t, changes.New, 1)
	assert.Equal(t, models.ItemID("item_brand_new"), changes.New[0].GetID())
}

func TestItemService_EnrichItem(t *testing.T) {
	var requestCount int
	var mu = make(chan struct{}, 1)
	mu <- struct{}{}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-mu
		requestCount++
		mu <- struct{}{}

		switch r.URL.Path {
		case "/og":
			fmt.Fprint(w, `<html><head>
<meta property="og:title" content="OG Article">
<meta property="og:description" content="An interesting summary.">
<meta property="og:image" content="https://example.com/images/cover.png">
</head><body><p>Body content of the article, long enough for readability processing.</p></body></html>`)
		case "/img":
			fmt.Fprint(w, `<html><body><img src="/images/photo.png" alt="A photo"></body></html>`)
		case "/error":
			w.WriteHeader(http.StatusInternalServerError)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)

	newItem := func(path string, mutate ...func(*models.Item)) *models.Item {
		return buildTestItem("item_"+strings.TrimPrefix(path, "/"), append([]func(*models.Item){
			func(i *models.Item) { i.URL = server.URL + path },
		}, mutate...)...)
	}

	feed := buildTestFeed("feed_1")

	t.Run("cancelled context returns error", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		svc, _ := newTestItemService(t)
		err := svc.EnrichItem(ctx, feed, buildTestItem("item_1"))
		require.Error(t, err)
		assert.ErrorContains(t, err, "enrich item cancelled")
	})

	t.Run("relative item URL is rejected", func(t *testing.T) {
		svc, _ := newTestItemService(t)
		item := buildTestItem("item_2", func(i *models.Item) { i.URL = "/relative/path" })

		err := svc.EnrichItem(context.Background(), feed, item)
		require.Error(t, err)

		apiErr, isAPIErr := errors.AsType[*models.APIError](err)
		require.True(t, isAPIErr)
		assert.Equal(t, http.StatusUnprocessableEntity, apiErr.StatusCode)
	})

	t.Run("unparseable item URL is rejected", func(t *testing.T) {
		svc, _ := newTestItemService(t)
		item := buildTestItem("item_3", func(i *models.Item) { i.URL = "://bad url" })

		err := svc.EnrichItem(context.Background(), feed, item)
		require.Error(t, err)

		apiErr, isAPIErr := errors.AsType[*models.APIError](err)
		require.True(t, isAPIErr)
		assert.Equal(t, http.StatusInternalServerError, apiErr.StatusCode)
	})

	t.Run("no enrichment needed", func(t *testing.T) {
		svc, _ := newTestItemService(t)
		item := buildTestItem("item_4", func(i *models.Item) {
			i.URL = server.URL + "/og"
			i.Description = new("Already has a description")
			i.Image = models.NewRemoteImage("https://example.com/already.png", "Already")
		})

		before := requestCount
		err := svc.EnrichItem(context.Background(), feed, item)
		require.NoError(t, err)
		assert.Equal(t, before, requestCount, "expected no fetch when item needs no enrichment")
	})

	t.Run("enriches description and image from opengraph data", func(t *testing.T) {
		svc, _ := newTestItemService(t)
		item := newItem("/og")

		err := svc.EnrichItem(context.Background(), feed, item)
		require.NoError(t, err)

		require.NotNil(t, item.Description)
		assert.Equal(t, "An interesting summary.", *item.Description)
		require.NotNil(t, item.Image)
		assert.Equal(t, "https://example.com/images/cover.png", item.Image.URL)
	})

	t.Run("enriches image from content img tag", func(t *testing.T) {
		svc, _ := newTestItemService(t)
		item := newItem("/img")

		err := svc.EnrichItem(context.Background(), feed, item)
		require.NoError(t, err)

		require.NotNil(t, item.Image)
		assert.Equal(t, server.URL+"/images/photo.png", item.Image.URL)
	})

	t.Run("fetch error is reported", func(t *testing.T) {
		svc, _ := newTestItemService(t)
		item := newItem("/error")

		err := svc.EnrichItem(context.Background(), feed, item)
		require.Error(t, err)

		apiErr, isAPIErr := errors.AsType[*models.APIError](err)
		require.True(t, isAPIErr)
		assert.Equal(t, http.StatusInternalServerError, apiErr.StatusCode)
	})
}

func TestItemService_EnrichItemBatch(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `<html><head>
<meta property="og:description" content="Summary for %s">
</head><body><p>Body content of the article for enrichment processing.</p></body></html>`, r.URL.Path)
	}))
	t.Cleanup(server.Close)

	svc, fake := newTestItemService(t)

	itemA := buildTestItem("item_batch_a", func(i *models.Item) { i.URL = server.URL + "/a" })
	itemB := buildTestItem("item_batch_b", func(i *models.Item) { i.URL = server.URL + "/b" })

	count, err := svc.EnrichItemBatch(context.Background(), buildTestFeed("feed_1"), models.Items{itemA, itemB})
	require.NoError(t, err)
	assert.Equal(t, 2, count)

	// Both items should have been enriched and stored in the backend.
	batch := models.Items{itemA, itemB}
	for _, item := range batch {
		doc, found := fake.getDoc("items", string(item.GetID()))
		require.True(t, found, "expected item %s stored", item.GetID())
		assert.Contains(t, string(doc), "Summary for "+strings.TrimPrefix(item.URL, server.URL))
	}
}

func TestEnrichItemImage(t *testing.T) {
	itemURL, err := url.Parse("https://example.com/article/page")
	require.NoError(t, err)

	decodeOG := func(t *testing.T, html string) *htmlx.OpenGraph {
		t.Helper()
		og, err := htmlx.DecodeOpengraph(strings.NewReader(html))
		if err != nil {
			return nil
		}
		return og
	}

	t.Run("opengraph absolute image", func(t *testing.T) {
		item := buildTestItem("item_og_abs")
		og := decodeOG(t, `<html><head>
<meta property="og:title" content="OG Title">
<meta property="og:image" content="https://cdn.example.com/abs.png">
</head><body></body></html>`)

		img := enrichItemImage(item, itemURL, bytes.NewBufferString(""), og, nil)
		require.NotNil(t, img)
		assert.Equal(t, "https://cdn.example.com/abs.png", img.URL)
	})

	t.Run("opengraph relative image is resolved against item URL", func(t *testing.T) {
		item := buildTestItem("item_og_rel")
		og := decodeOG(t, `<html><head>
<meta property="og:title" content="OG Title">
<meta property="og:image" content="/images/rel.png">
</head><body></body></html>`)

		img := enrichItemImage(item, itemURL, bytes.NewBufferString(""), og, nil)
		require.NotNil(t, img)
		assert.Equal(t, "https://example.com/images/rel.png", img.URL)
	})

	t.Run("falls back to relative img tag in content", func(t *testing.T) {
		item := buildTestItem("item_imgtag")
		// htmlx.ExtractImage only resolves relative image URLs; absolute ones fall through.
		content := bytes.NewBufferString(
			`<html><body><img src="/photos/pic.png" alt="Pic"></body></html>`,
		)

		img := enrichItemImage(item, itemURL, content, nil, nil)
		require.NotNil(t, img)
		assert.Equal(t, "https://example.com/photos/pic.png", img.URL)
	})

	t.Run("no image available", func(t *testing.T) {
		item := buildTestItem("item_none")
		content := bytes.NewBufferString("<html><body><p>No images here.</p></body></html>")

		img := enrichItemImage(item, itemURL, content, nil, nil)
		assert.Nil(t, img)
	})
}

func TestItemService_GetTopCategoriesForItems(t *testing.T) {
	svc, fake := newTestItemService(t)
	ctx := context.Background()

	seedTestItem(t, fake, buildTestItem("item_cat_1", func(i *models.Item) {
		i.Categories = []models.Category{"tech", "news"}
	}))
	seedTestItem(t, fake, buildTestItem("item_cat_2", func(i *models.Item) {
		i.Categories = []models.Category{"tech"}
	}))
	seedTestItem(t, fake, buildTestItem("item_cat_3", func(i *models.Item) {
		i.Categories = []models.Category{""}
	}))

	counts, err := svc.GetTopCategoriesForItems(ctx, search.MatchAllQuery())
	require.NoError(t, err)
	require.Len(t, counts, 2)

	// The fake returns buckets sorted by doc count descending.
	assert.Equal(t, models.CategoryCount{Category: "tech", Count: 2}, counts[0])
	assert.Equal(t, models.CategoryCount{Category: "news", Count: 1}, counts[1])
	for _, c := range counts {
		assert.NotEmpty(t, c.Category, "empty category keys should be skipped")
	}
}

func TestItemService_GetTopLanguageCountsForItems(t *testing.T) {
	svc, fake := newTestItemService(t)
	ctx := context.Background()

	seedTestItem(t, fake, buildTestItem("item_lang_1", func(i *models.Item) {
		lang := models.Language("en")
		i.Language = &lang
	}))
	seedTestItem(t, fake, buildTestItem("item_lang_2", func(i *models.Item) {
		lang := models.Language("en")
		i.Language = &lang
	}))
	seedTestItem(t, fake, buildTestItem("item_lang_3", func(i *models.Item) {
		lang := models.Language("de")
		i.Language = &lang
	}))

	counts, err := svc.GetTopLanguageCountsForItems(ctx, search.MatchAllQuery())
	require.NoError(t, err)
	require.Len(t, counts, 2)
	assert.Equal(t, int64(2), counts["en"])
	assert.Equal(t, int64(1), counts["de"])
}

func TestBuildItemQueries(t *testing.T) {
	now := time.Now().UTC()

	t.Run("no subscriptions returns nil", func(t *testing.T) {
		user := &models.User{}
		queries := BuildItemQueries(user, models.ViewUnread, nil)
		assert.Nil(t, queries)
	})

	t.Run("favorites view filters on user item favorites", func(t *testing.T) {
		user := &models.User{ItemFavorites: []models.ItemID{"item_fav_1", "item_fav_2"}}
		subs := models.Subscriptions{
			buildTestSubscription("sub_1", "feed_1", nil, &now, nil),
		}

		queries := BuildItemQueries(user, models.ViewFavorites, subs)
		require.Len(t, queries, 1)

		jsons := applyQueryOptions(t, queries)
		assert.Contains(t, jsons[0], "item_fav_1")
		assert.Contains(t, jsons[0], "item_fav_2")
	})

	t.Run("unread view excludes read items", func(t *testing.T) {
		user := &models.User{}
		subs := models.Subscriptions{
			buildTestSubscription("sub_1", "feed_1", map[models.ItemID]models.ArticleState{
				"item_read":   {Read: true},
				"item_unread": {Read: false},
			}, &now, nil),
		}

		queries := BuildItemQueries(user, models.ViewUnread, subs)
		require.Len(t, queries, 1)

		jsons := applyQueryOptions(t, queries)
		assert.Contains(t, jsons[0], "must_not")
		assert.Contains(t, jsons[0], "feed_1")
	})

	t.Run("read view excludes unread items", func(t *testing.T) {
		user := &models.User{}
		subs := models.Subscriptions{
			buildTestSubscription("sub_1", "feed_1", map[models.ItemID]models.ArticleState{
				"item_read":   {Read: true},
				"item_unread": {Read: false},
			}, &now, nil),
		}

		queries := BuildItemQueries(user, models.ViewRead, subs)
		require.Len(t, queries, 1)

		jsons := applyQueryOptions(t, queries)
		assert.Contains(t, jsons[0], "must_not")
		assert.Contains(t, jsons[0], "feed_1")
	})

	t.Run("all view matches subscribed feeds", func(t *testing.T) {
		user := &models.User{}
		subs := models.Subscriptions{
			buildTestSubscription("sub_1", "feed_1", nil, &now, nil),
			buildTestSubscription("sub_2", "feed_2", nil, &now, nil),
		}

		queries := BuildItemQueries(user, models.ViewAll, subs)
		require.Len(t, queries, 1)

		jsons := applyQueryOptions(t, queries)
		assert.Contains(t, jsons[0], "feed_1")
		assert.Contains(t, jsons[0], "feed_2")
	})

	t.Run("subscriptions without a feed ID are skipped", func(t *testing.T) {
		user := &models.User{}
		subs := models.Subscriptions{
			{SubscriptionID: "sub_search", Type: models.SubscriptionTypeSearch},
			{SubscriptionID: "sub_group", Type: models.SubscriptionTypeGroup},
		}

		queries := BuildItemQueries(user, models.ViewUnread, subs)
		// Only the view-level query is generated; the non-feed subscriptions contribute nothing.
		require.Len(t, queries, 1)
	})

	t.Run("subscriptions with article filters produce their own clauses", func(t *testing.T) {
		user := &models.User{}
		filters := &models.ArticleFilters{Text: new("golang")}
		subs := models.Subscriptions{
			buildTestSubscription("sub_filtered", "feed_filtered", nil, &now, filters),
		}

		for _, view := range []models.View{models.ViewUnread, models.ViewRead, models.ViewAll} {
			queries := BuildItemQueries(user, view, subs)
			require.Len(t, queries, 1, "view %s", view)

			jsons := applyQueryOptions(t, queries)
			assert.Contains(t, strings.Join(jsons, " "), "feed_filtered", "view %s", view)
		}
	})
}

func TestUnreadItemsForSubscriptionClause(t *testing.T) {
	markedRead := time.Now().UTC()
	maxHistory := markedRead.Add(-30 * 24 * time.Hour)
	subs := buildTestSubscription("sub_1", "feed_1", map[models.ItemID]models.ArticleState{
		"item_read": {Read: true},
	}, &markedRead, nil)

	jsons := applyQueryOptions(t, []search.QueryOption{UnreadItemsForSubscriptionClause(subs, maxHistory)})
	require.Len(t, jsons, 1)

	assert.Contains(t, jsons[0], "feed_1")
	assert.Contains(t, jsons[0], markedRead.Format("2006-01-02T15:04:05Z"))
}

func TestReadItemsForSubscriptionClause(t *testing.T) {
	markedRead := time.Now().UTC()
	maxHistory := markedRead.Add(-30 * 24 * time.Hour)
	subs := buildTestSubscription("sub_1", "feed_1", map[models.ItemID]models.ArticleState{
		"item_unread": {Read: false},
	}, &markedRead, nil)

	jsons := applyQueryOptions(t, []search.QueryOption{ReadItemsForSubscriptionClause(subs, maxHistory)})
	require.Len(t, jsons, 1)

	assert.Contains(t, jsons[0], "feed_1")
	assert.Contains(t, jsons[0], markedRead.Format("2006-01-02T15:04:05Z"))
}

func TestAllItemsForSubscriptionClause(t *testing.T) {
	subs := buildTestSubscription("sub_1", "feed_1", nil, nil, nil)

	jsons := applyQueryOptions(t, []search.QueryOption{AllItemsForSubscriptionClause(subs, time.Time{})})
	require.Len(t, jsons, 1)

	assert.Contains(t, jsons[0], "feed_1")
}

func TestItemSortCombinations(t *testing.T) {
	newest := models.SortNewestFirst
	oldest := models.SortOldestFirst
	relevant := models.SortMostRelevant
	unknown := models.Sort("bogus")

	tests := []struct {
		name     string
		sort     *models.Sort
		contains []string
	}{
		{"nil sort defaults to _doc", nil, []string{"_doc"}},
		{"newest first", &newest, []string{"published", "desc", "item_id"}},
		{"oldest first", &oldest, []string{"published", "asc", "item_id"}},
		{"most relevant", &relevant, []string{"_score", "desc"}},
		{"unknown sort defaults to _doc", &unknown, []string{"_doc"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sorting := ItemSortCombinations(tt.sort)
			require.NotNil(t, sorting)

			data, err := json.Marshal(sorting.ToSort())
			require.NoError(t, err)
			for _, want := range tt.contains {
				assert.Contains(t, string(data), want)
			}
		})
	}
}

func TestFetchItemContentDirect(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/error" {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		fmt.Fprint(w, "<html><body>hello</body></html>")
	}))
	t.Cleanup(server.Close)

	httpClient := resty.New()

	t.Run("successful fetch", func(t *testing.T) {
		sourceURL, err := url.Parse(server.URL + "/page")
		require.NoError(t, err)

		content, err := fetchItemContentDirect(context.Background(), httpClient, sourceURL)
		require.NoError(t, err)
		assert.Equal(t, "<html><body>hello</body></html>", string(content))
	})

	t.Run("server error is reported as APIError", func(t *testing.T) {
		sourceURL, err := url.Parse(server.URL + "/error")
		require.NoError(t, err)

		_, err = fetchItemContentDirect(context.Background(), httpClient, sourceURL)
		require.Error(t, err)

		apiErr, isAPIErr := errors.AsType[*models.APIError](err)
		require.True(t, isAPIErr)
		assert.Equal(t, http.StatusInternalServerError, apiErr.StatusCode)
	})

	t.Run("cancelled context returns error", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		sourceURL, err := url.Parse(server.URL + "/page")
		require.NoError(t, err)

		_, err = fetchItemContentDirect(ctx, httpClient, sourceURL)
		require.Error(t, err)
	})
}

func TestNewItemsFromZyteArticles(t *testing.T) {
	feed := buildTestFeed("feed_1", func(f *models.Feed) {
		f.SourceType = models.SourceTypeRSS
	})

	articles := &zyte.ArticleList{
		Articles: []zyte.Article{
			{
				URL:             "https://example.com/article-1",
				Headline:        new("Article One"),
				Description:     new("A first article"),
				DatePublished:   new("2026-01-02T10:00:00+00:00"),
				DateModified:    new("2026-01-03T11:00:00+00:00"),
				InLanguage:      new("en"),
				ArticleBodyHtml: new("<p>Article body content</p>"),
				Authors:         []zyte.Author{{Name: "Alice"}},
				MainImage:       &zyte.RemoteMedia{URL: "https://example.com/images/main.png"},
			},
			{
				// Not an absolute URL: should be skipped.
				URL:      "/relative/article",
				Headline: new("Skipped"),
			},
		},
	}

	items, err := newItemsFromZyteArticles(context.Background(), feed, articles)
	require.NoError(t, err)
	require.Len(t, items, 1)

	item := items[0]
	assert.True(t, strings.HasPrefix(item.GetID(), "item_"))
	assert.Equal(t, models.FeedID("feed_1"), item.GetFeedID())
	assert.Equal(t, "Article One", item.Title)
	assert.Equal(t, "https://example.com/article-1", item.URL)
	assert.Equal(t, []string{"Alice"}, item.Authors)
	assert.Equal(t, "en", item.GetLanguage())
	assert.Contains(t, item.GetContent(), "Article body content")

	assert.True(t, item.Published.Equal(time.Date(2026, 1, 2, 10, 0, 0, 0, time.UTC)))
	require.NotNil(t, item.Updated)
	assert.True(t, item.Updated.Equal(time.Date(2026, 1, 3, 11, 0, 0, 0, time.UTC)))

	require.NotNil(t, item.Image)
	assert.Equal(t, "https://example.com/images/main.png", item.Image.URL)
}

func TestRoundDownTo5Min(t *testing.T) {
	tests := []struct {
		name     string
		input    time.Time
		expected time.Time
	}{
		{
			name:     "exact boundary unchanged",
			input:    time.Date(2026, 1, 2, 10, 5, 0, 0, time.UTC),
			expected: time.Date(2026, 1, 2, 10, 5, 0, 0, time.UTC),
		},
		{
			name:     "floors to previous boundary",
			input:    time.Date(2026, 1, 2, 10, 7, 30, 0, time.UTC),
			expected: time.Date(2026, 1, 2, 10, 5, 0, 0, time.UTC),
		},
		{
			name:     "start of hour",
			input:    time.Date(2026, 1, 2, 10, 0, 0, 0, time.UTC),
			expected: time.Date(2026, 1, 2, 10, 0, 0, 0, time.UTC),
		},
		{
			name:     "converts to UTC",
			input:    time.Date(2026, 1, 2, 10, 7, 0, 0, time.FixedZone("CST", 8*60*60)),
			expected: time.Date(2026, 1, 2, 2, 5, 0, 0, time.UTC),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.expected, roundDownTo5Min(tt.input))
		})
	}
}

func TestMostRecent(t *testing.T) {
	earlier := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	later := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)

	assert.True(t, mostRecent(later, earlier).Equal(later))
	assert.True(t, mostRecent(earlier, later).Equal(later))
	assert.True(t, mostRecent(earlier, earlier).Equal(earlier))
}

func TestItemService_Close(t *testing.T) {
	t.Parallel()
	svc, _ := newTestItemService(t)
	require.NoError(t, svc.Close())
	// Close is idempotent: the underlying closeOnce must not run the
	// cleanup twice nor return an error on subsequent calls.
	require.NoError(t, svc.Close())
}
