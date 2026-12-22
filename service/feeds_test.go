/*
 * Copyright (c) 2026 Immanent Tech
 * SPDX-License-Identifier: AGPL-3.0-or-later
 */

package service

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/go-resty/resty/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/immanent-tech/foragd/models"
	"github.com/immanent-tech/foragd/providers/opensearch/bulk"
)

func newTestFeedService(t *testing.T) (*FeedService, *fakeOpenSearch) {
	t.Helper()

	fake := newFakeOpenSearch()
	osc := newFakeOpenSearchClient(t, fake)

	indexer, err := bulk.New(osc)
	require.NoError(t, err, "create bulk indexer")

	ctx := context.Background()

	itemsSvc, err := LoadItemsService(ctx, osc, indexer, resty.New())
	require.NoError(t, err, "load items service")
	t.Cleanup(func() { _ = itemsSvc.Close() })

	feedsSvc, err := LoadFeedsService(ctx, osc, indexer, resty.New(), itemsSvc)
	require.NoError(t, err, "load feeds service")
	t.Cleanup(func() { _ = feedsSvc.Close() })

	return feedsSvc, fake
}

func strPtr(s string) *string { return &s }

// seedTestFeedFull seeds a fully populated feed. Every field that would trigger an
// external enrichment call in the service (empty description → fetchFeedDescription,
// empty domain → updateFeedDomain) is populated, so tests stay hermetic.
func seedTestFeedFull(t *testing.T, fake *fakeOpenSearch, id models.FeedID, mutate ...func(*models.Feed)) *models.Feed {
	t.Helper()

	feed := &models.Feed{
		FeedID:      id,
		CreatedAt:   time.Now().UTC(),
		FetchMethod: models.FeedFetchMethodDirect,
		Domain:      "example.com",
		Title:       "Feed " + id,
		URL:         "https://" + id + ".example.com",
		SourceURLs:  []models.URL{"https://" + id + ".example.com/feed.xml"},
		Description: strPtr("Description of " + id),
		SourceType:  "rss",
	}
	for _, fn := range mutate {
		fn(feed)
	}
	fake.seed(t, "feeds", string(id), feed)
	return feed
}

func TestFeedService_GetFeed(t *testing.T) {
	feedsSvc, fake := newTestFeedService(t)

	seedTestFeedFull(t, fake, "feed_1")

	t.Run("found", func(t *testing.T) {
		feed, err := feedsSvc.GetFeed(context.Background(), "feed_1")
		require.NoError(t, err)
		require.NotNil(t, feed)
		assert.Equal(t, models.FeedID("feed_1"), feed.GetID())
		assert.Equal(t, "example.com", feed.Domain)
	})

	t.Run("missing returns ErrNotFound", func(t *testing.T) {
		// Unlike SubscriptionService.GetSubscription, GetFeed surfaces the miss as
		// models.ErrNotFound.
		feed, err := feedsSvc.GetFeed(context.Background(), "feed_missing")
		require.ErrorIs(t, err, models.ErrNotFound)
		assert.Nil(t, feed)
	})
}

func TestFeedService_GetFeeds(t *testing.T) {
	feedsSvc, fake := newTestFeedService(t)

	seedTestFeedFull(t, fake, "feed_1")
	seedTestFeedFull(t, fake, "feed_2")

	feeds, err := feedsSvc.GetFeeds(context.Background(), "feed_1", "feed_2", "feed_missing")
	require.NoError(t, err)
	require.Len(t, feeds, 2, "the missing feed should be filtered out, not error")

	var ids []models.FeedID
	for _, feed := range feeds {
		ids = append(ids, feed.GetID())
	}
	assert.ElementsMatch(t, []models.FeedID{"feed_1", "feed_2"}, ids)
	assert.Contains(t, fake.requestPaths(), http.MethodPost+" /feeds__ro/_mget")
}

func TestFeedService_GetAllFeedsExcept(t *testing.T) {
	feedsSvc, fake := newTestFeedService(t)

	seedTestFeedFull(t, fake, "feed_1")
	seedTestFeedFull(t, fake, "feed_2")
	seedTestFeedFull(t, fake, "feed_3")

	t.Run("excludes the given ids", func(t *testing.T) {
		feeds, err := feedsSvc.GetAllFeedsExcept(context.Background(), "feed_2")
		require.NoError(t, err)
		require.Len(t, feeds, 2)

		var ids []models.FeedID
		for _, feed := range feeds {
			ids = append(ids, feed.GetID())
		}
		assert.ElementsMatch(t, []models.FeedID{"feed_1", "feed_3"}, ids)
	})

	t.Run("no exclusions returns everything", func(t *testing.T) {
		feeds, err := feedsSvc.GetAllFeedsExcept(context.Background())
		require.NoError(t, err)
		require.Len(t, feeds, 3)
	})
}

func TestFeedService_GetUnclassifiedFeeds(t *testing.T) {
	feedsSvc, fake := newTestFeedService(t)

	seedTestFeedFull(t, fake, "feed_uncat", func(f *models.Feed) {
		f.Categories = []models.Category{"Uncategorized"}
	})
	seedTestFeedFull(t, fake, "feed_classified", func(f *models.Feed) {
		f.Categories = []models.Category{"Technology"}
	})
	seedTestFeedFull(t, fake, "feed_nocat") // no categories at all

	// The query targets the categories.raw keyword subfield; the fake resolves it
	// against the base categories field.
	feeds, err := feedsSvc.GetUnclassifiedFeeds(context.Background())
	require.NoError(t, err)
	require.Len(t, feeds, 1)
	assert.Equal(t, models.FeedID("feed_uncat"), feeds[0].GetID())
}

func TestFeedService_GetNewFeedsSince(t *testing.T) {
	feedsSvc, fake := newTestFeedService(t)

	// Truncate to seconds so RFC3339 string comparison in the fake's range matcher
	// is chronologically exact.
	ts := time.Now().UTC().Truncate(time.Second)

	seedTestFeedFull(t, fake, "feed_old", func(f *models.Feed) {
		f.LastFetched = ts.Add(-time.Hour)
	})
	seedTestFeedFull(t, fake, "feed_boundary", func(f *models.Feed) {
		f.LastFetched = ts // BeforeQuery is inclusive (lte)
	})
	seedTestFeedFull(t, fake, "feed_new", func(f *models.Feed) {
		f.LastFetched = ts.Add(time.Hour)
	})

	feeds, err := feedsSvc.GetNewFeedsSince(context.Background(), ts)
	require.NoError(t, err)

	var ids []models.FeedID
	for _, feed := range feeds {
		ids = append(ids, feed.GetID())
	}
	assert.ElementsMatch(t, []models.FeedID{"feed_old", "feed_boundary"}, ids)
}

func TestFeedService_GetFeedsByURLs(t *testing.T) {
	feedsSvc, fake := newTestFeedService(t)

	seedTestFeedFull(t, fake, "feed_exact") // https://feed_exact.example.com/feed.xml
	seedTestFeedFull(t, fake, "feed_trailing", func(f *models.Feed) {
		f.SourceURLs = []models.URL{"https://trailing.example.com/feed.xml/"}
	})
	seedTestFeedFull(t, fake, "feed_other")

	t.Run("exact url", func(t *testing.T) {
		feeds, err := feedsSvc.GetFeedsByURLs(context.Background(), "https://feed_exact.example.com/feed.xml")
		require.NoError(t, err)
		require.Len(t, feeds, 1)
		assert.Equal(t, models.FeedID("feed_exact"), feeds[0].GetID())
	})

	t.Run("matches with and without trailing slash", func(t *testing.T) {
		feeds, err := feedsSvc.GetFeedsByURLs(context.Background(), "https://trailing.example.com/feed.xml")
		require.NoError(t, err)
		require.Len(t, feeds, 1)
		assert.Equal(t, models.FeedID("feed_trailing"), feeds[0].GetID())
	})
}

func TestFeedService_AddFeed(t *testing.T) {
	feedsSvc, fake := newTestFeedService(t)

	ctx := context.Background()

	feed := &models.Feed{
		FeedID:      "feed_new",
		CreatedAt:   time.Now().UTC(),
		FetchMethod: models.FeedFetchMethodDirect,
		Domain:      "new.example.com",
		Title:       "New Feed",
		URL:         "https://new.example.com",
		SourceURLs:  []models.URL{"https://new.example.com/feed.xml"},
	}

	require.NoError(t, feedsSvc.AddFeed(ctx, feed))

	// AddFeed queues into the bulk indexer, which flushes on its own interval;
	// flush explicitly so the document is written before asserting.
	require.NoError(t, feedsSvc.indexer.Flush(ctx))

	t.Run("document was indexed", func(t *testing.T) {
		_, ok := fake.getDoc("feeds", "feed_new")
		assert.True(t, ok, "feed should exist in the fake store")
		assert.Contains(t, fake.requestPaths(), http.MethodPost+" /_bulk")
	})

	t.Run("feed is retrievable", func(t *testing.T) {
		got, err := feedsSvc.GetFeed(ctx, "feed_new")
		require.NoError(t, err)
		require.NotNil(t, got)
		assert.Equal(t, "New Feed", got.GetTitle())
	})
}

func TestFeedService_UpdateFeed(t *testing.T) {
	feedsSvc, fake := newTestFeedService(t)

	ctx := context.Background()
	stored := seedTestFeedFull(t, fake, "feed_1")

	stored.Title = "Updated Title"
	stored.URL = "https://updated.example.com"

	require.NoError(t, feedsSvc.UpdateFeed(ctx, stored))

	t.Run("document was updated in the store", func(t *testing.T) {
		raw, ok := fake.getDoc("feeds", "feed_1")
		require.True(t, ok)

		var updated models.Feed
		require.NoError(t, json.Unmarshal(raw, &updated))
		assert.Equal(t, "Updated Title", updated.Title)
		assert.Equal(t, "https://updated.example.com", updated.URL)
	})

	t.Run("cache was replaced", func(t *testing.T) {
		got, err := feedsSvc.GetFeed(ctx, "feed_1")
		require.NoError(t, err)
		require.NotNil(t, got)
		assert.Equal(t, "Updated Title", got.GetTitle())
	})
}

func TestFeedService_updateFeedData(t *testing.T) {
	feedsSvc, _ := newTestFeedService(t)
	ctx := context.Background()

	// Every enrichment-triggering field is populated so updateFeedData makes no
	// external calls (no description fetch, no domain derivation).
	newBase := func() *models.Feed {
		return &models.Feed{
			FeedID:      "feed_1",
			CreatedAt:   time.Now().UTC(),
			FetchMethod: models.FeedFetchMethodDirect,
			Domain:      "example.com",
			Title:       "Original Title",
			URL:         "https://original.example.com",
			SourceURLs:  []models.URL{"https://original.example.com/feed.xml"},
			Description: strPtr("Original description"),
			SourceType:  "rss",
			Copyright:   strPtr("CC-BY"),
			Language:    strPtr("en"),
			Categories:  []models.Category{"Technology"},
			Authors:     []string{"ann"},
		}
	}

	t.Run("no changes for identical feeds", func(t *testing.T) {
		changes := feedsSvc.updateFeedData(ctx, newBase(), newBase())
		assert.Empty(t, changes)
	})

	t.Run("title change", func(t *testing.T) {
		newData := newBase()
		newData.Title = "New Title"

		changes := feedsSvc.updateFeedData(ctx, newBase(), newData)
		require.Contains(t, changes, "title")
		assert.Equal(t, "Original Title", changes["title"].Old)
		assert.Equal(t, "New Title", changes["title"].New)
	})

	t.Run("description change", func(t *testing.T) {
		newData := newBase()
		newData.Description = strPtr("New description")

		changes := feedsSvc.updateFeedData(ctx, newBase(), newData)
		require.Contains(t, changes, "description")
	})

	t.Run("link change", func(t *testing.T) {
		newData := newBase()
		newData.URL = "https://new.example.com"

		changes := feedsSvc.updateFeedData(ctx, newBase(), newData)
		require.Contains(t, changes, "link")
	})

	t.Run("domain change", func(t *testing.T) {
		newData := newBase()
		newData.Domain = "new.example.com"

		changes := feedsSvc.updateFeedData(ctx, newBase(), newData)
		require.Contains(t, changes, "domain")
	})

	t.Run("source type change", func(t *testing.T) {
		newData := newBase()
		newData.SourceType = "atom"

		changes := feedsSvc.updateFeedData(ctx, newBase(), newData)
		require.Contains(t, changes, "source_type")
	})

	t.Run("copyright change is case-insensitive", func(t *testing.T) {
		newData := newBase()
		newData.Copyright = strPtr("cc-by")

		changes := feedsSvc.updateFeedData(ctx, newBase(), newData)
		assert.NotContains(t, changes, "copyright")
	})

	t.Run("language change is case-insensitive", func(t *testing.T) {
		newData := newBase()
		newData.Language = strPtr("EN")

		changes := feedsSvc.updateFeedData(ctx, newBase(), newData)
		assert.NotContains(t, changes, "language")
	})

	t.Run("source urls are merged", func(t *testing.T) {
		newData := newBase()
		newData.SourceURLs = []models.URL{"https://second.example.com/feed.xml"}

		changes := feedsSvc.updateFeedData(ctx, newBase(), newData)
		require.Contains(t, changes, "source_urls")
		assert.ElementsMatch(t, []models.URL{
			"https://original.example.com/feed.xml",
			"https://second.example.com/feed.xml",
		}, newData.SourceURLs)
	})

	t.Run("authors are merged and sorted", func(t *testing.T) {
		newData := newBase()
		newData.Authors = []string{"bob", "carol"}

		changes := feedsSvc.updateFeedData(ctx, newBase(), newData)
		require.Contains(t, changes, "authors")
		assert.Equal(t, []string{"ann", "bob", "carol"}, newData.Authors)
	})

	t.Run("categories are merged", func(t *testing.T) {
		newData := newBase()
		newData.Categories = []models.Category{"Science", "Technology"}

		changes := feedsSvc.updateFeedData(ctx, newBase(), newData)
		require.Contains(t, changes, "categories")
		assert.Equal(t, []models.Category{"Science", "Technology"}, newData.Categories)
	})

	t.Run("empty categories inherit the old ones", func(t *testing.T) {
		old := newBase()
		newData := newBase()
		newData.Categories = nil

		changes := feedsSvc.updateFeedData(ctx, old, newData)
		assert.NotContains(t, changes, "categories")
		assert.Equal(t, old.Categories, newData.Categories)
	})
}

func TestFeedService_GenerateOPML(t *testing.T) {
	feedsSvc, fake := newTestFeedService(t)

	seedTestFeedFull(t, fake, "feed_1")
	seedTestFeedFull(t, fake, "feed_2")

	t.Run("includes the requested feeds", func(t *testing.T) {
		data, err := feedsSvc.GenerateOPML(context.Background(), "feed_1", "feed_2")
		require.NoError(t, err)
		assert.True(t, bytes.HasPrefix(data, []byte(xml.Header)))
		assert.Contains(t, string(data), "<opml")
		assert.Contains(t, string(data), "Feed feed_1")
		assert.Contains(t, string(data), "https://feed_1.example.com/feed.xml")
	})

	t.Run("no ids produces an empty export", func(t *testing.T) {
		data, err := feedsSvc.GenerateOPML(context.Background())
		require.NoError(t, err)
		assert.Contains(t, string(data), "<opml")
		assert.NotContains(t, string(data), "feed_1.example.com")
	})
}

func TestFeedService_ClassifyFeed(t *testing.T) {
	feedsSvc, _ := newTestFeedService(t)
	ctx := context.Background()

	t.Run("no items is a no-op", func(t *testing.T) {
		feed := &models.Feed{FeedID: "feed_1"}
		require.NoError(t, feedsSvc.ClassifyFeed(ctx, feed))
		assert.Empty(t, feed.Categories)
	})

	t.Run("little content is marked Uncategorized", func(t *testing.T) {
		feed := &models.Feed{
			FeedID:      "feed_1",
			Description: strPtr("A short feed."),
			Items:       []*models.Item{{Content: strPtr("hello world")}},
		}
		require.NoError(t, feedsSvc.ClassifyFeed(ctx, feed))
		assert.Equal(t, []models.Category{"Uncategorized"}, feed.Categories)
	})

	t.Run("enough content leaves categories to the currently disabled classifier", func(t *testing.T) {
		feed := &models.Feed{
			FeedID: "feed_1",
			Items:  []*models.Item{{Content: strPtr(strings.Repeat("word ", 30))}},
		}
		require.NoError(t, feedsSvc.ClassifyFeed(ctx, feed))
		assert.Empty(t, feed.Categories)
	})
}

func TestFeedService_ApplyFeedUpdates(t *testing.T) {
	feedsSvc, fake := newTestFeedService(t)
	ctx := context.Background()

	lastFetched := time.Now().UTC().Truncate(time.Second).Add(-time.Hour)
	oldData := seedTestFeedFull(t, fake, "feed_1", func(f *models.Feed) {
		f.LastFetched = lastFetched
	})

	// newData has no items, so the update path skips enrichment and only writes
	// back metadata (title change, last-fetched preserved, updated stamped).
	newData := &models.Feed{
		FeedID:      "feed_1",
		CreatedAt:   oldData.CreatedAt,
		FetchMethod: models.FeedFetchMethodDirect,
		Domain:      "example.com",
		Title:       "Updated Title",
		URL:         "https://feed_1.example.com",
		SourceURLs:  []models.URL{"https://feed_1.example.com/feed.xml"},
		Description: strPtr("Description of feed_1"),
		SourceType:  "rss",
	}

	require.NoError(t, feedsSvc.ApplyFeedUpdates(ctx, oldData, newData))

	t.Run("feed metadata was written back", func(t *testing.T) {
		raw, ok := fake.getDoc("feeds", "feed_1")
		require.True(t, ok)

		var stored models.Feed
		require.NoError(t, json.Unmarshal(raw, &stored))
		assert.Equal(t, "Updated Title", stored.Title)
		assert.True(t, lastFetched.Equal(stored.LastFetched), "last_fetched should be preserved when there are no items")
		require.NotNil(t, stored.Updated, "updated timestamp should be stamped")
	})
}