/*
 * Copyright (c) 2026 Immanent Tech
 * SPDX-License-Identifier: AGPL-3.0-or-later
 */

package templates_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/PuerkitoBio/goquery"
	"github.com/stretchr/testify/assert"

	"github.com/immanent-tech/foragd/models"
	"github.com/immanent-tech/foragd/web/templates"
)

func TestLatestArticles_Empty(t *testing.T) {
	doc := render(t, t.Context(), templates.SubscriptionLatestArticles(nil))
	if doc.Find("p").Text() != "No entries." {
		t.Fatal("invalid output")
	}
}

func TestListMarkAllButton_Label(t *testing.T) {
	var buf bytes.Buffer
	_ = templates.ListMarkAllSubscriptionsButton(templates.MarkAction{Path: "/x", Label: "Mark All Read", Read: true}).
		Render(context.Background(), &buf)
	doc, _ := goquery.NewDocumentFromReader(&buf)
	if doc.Find("button[hx-post='/x']").Length() != 1 {
		t.Fatal("missing button")
	}
	if !strings.Contains(doc.Text(), "Mark All Read") {
		t.Fatal("missing label")
	}
}

func TestListMarkButton_Label(t *testing.T) {
	var buf bytes.Buffer
	_ = templates.ListMarkSubscriptionButton(templates.MarkAction{Path: "/x", Label: "Mark All Read", Read: true}).
		Render(context.Background(), &buf)
	doc, _ := goquery.NewDocumentFromReader(&buf)
	if doc.Find("button[hx-post='/x']").Length() != 1 {
		t.Fatal("missing button")
	}
	if !strings.Contains(doc.Text(), "Mark All Read") {
		t.Fatal("missing label")
	}
}

func newListSubscriptionsResponse(view models.View, subs ...*models.Subscription) *models.ListSubscriptionsResponse {
	r := &models.ListSubscriptionsResponse{}
	r.Filters.View = view
	r.Subscriptions = subs
	return r
}

func TestListSubscriptions(t *testing.T) {
	sub := func(id string, titles ...string) *models.Subscription {
		articles := make([]*models.Article, 0, len(titles))
		for title := range slices.Values(titles) {
			articles = append(articles, &models.Article{
				Item: models.Item{
					ItemID: title,
					Title:  title,
				},
			})
		}
		return &models.Subscription{
			SubscriptionID: id,
			Articles:       articles,
		}
	}

	tests := []struct {
		name         string
		resp         *models.ListSubscriptionsResponse
		setupCtx     func() context.Context
		wantCards    int
		wantEmpty    bool
		wantMarkPath string // "" when the bulk button shouldn't exist
		wantArticles int
	}{
		{
			name: "empty list shows no-content and no grid",
			resp: newListSubscriptionsResponse(models.ViewUnread),
			setupCtx: func() context.Context {
				return models.UserToCtx(t.Context(), &models.User{})
			},
			wantCards: 0,
			wantEmpty: true,
		},
		{
			name: "unread view offers mark-all-read",
			resp: newListSubscriptionsResponse(models.ViewUnread, sub("a", "One", "Two"), sub("b")),
			setupCtx: func() context.Context {
				return models.UserToCtx(t.Context(), &models.User{})
			},
			wantCards:    2,
			wantMarkPath: "/subscriptions/" + string(models.MarkRead),
			wantArticles: 2,
		},
		{
			name: "all view offers mark-all-unread",
			resp: newListSubscriptionsResponse(models.ViewAll, sub("a", "One")),
			setupCtx: func() context.Context {
				return models.UserToCtx(t.Context(), &models.User{})
			},
			wantCards:    1,
			wantMarkPath: "/subscriptions/" + string(models.MarkUnread),
			wantArticles: 1,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ctx := tc.setupCtx()
			doc := render(t, ctx, templates.ListSubscriptions(tc.resp))

			if got := doc.Find("#grid-objects .card").Length(); got != tc.wantCards {
				t.Errorf("cards: got %d, want %d", got, tc.wantCards)
			}

			hasGrid := doc.Find("masonry-grid").Length() > 0
			if hasGrid == tc.wantEmpty {
				t.Errorf("grid present = %v, but wantEmpty = %v", hasGrid, tc.wantEmpty)
			}

			if tc.wantMarkPath == "" {
				if n := doc.Find("button[hx-post^='/subscriptions/mark']").Length(); n != 0 {
					t.Errorf("unexpected bulk button (%d)", n)
				}
			} else if doc.Find(`button[hx-post="`+tc.wantMarkPath+`"]`).Length() != 2 {
				t.Errorf("missing bulk button posting to %s", tc.wantMarkPath)
			}

			if got := doc.Find(".latest-items a[hx-get^='/articles/']").Length(); got != tc.wantArticles {
				t.Errorf("article links: got %d, want %d", got, tc.wantArticles)
			}

			// The poller must carry the current filters, or polling silently drifts.
			raw, ok := doc.Find("#updates").Attr("hx-vals")
			if !ok {
				t.Fatal("updates poller missing hx-vals")
			}
			var got, want map[string]any
			wantJSON, _ := json.Marshal(tc.resp.Filters)
			_ = json.Unmarshal([]byte(raw), &got)
			_ = json.Unmarshal(wantJSON, &want)
			if !reflect.DeepEqual(got, want) {
				t.Errorf("hx-vals mismatch:\n got %v\nwant %v", got, want)
			}
		})
	}
}

func TestEditFeedSubscription(t *testing.T) {
	tests := []struct {
		name        string
		request     *models.FeedSubscriptionRequest
		breadcrumbs templates.Breadcrumbs
		setupCtx    func() context.Context
		tests       func(t *testing.T, doc *goquery.Document)
	}{
		{
			name: "just nickname",
			request: &models.FeedSubscriptionRequest{
				Customisation: &models.SubscriptionCustomisation{
					Nickname: new("Test"),
				},
			},
			breadcrumbs: &MoqBreadcrumbs{
				PreviousFunc: func(ctx context.Context) (*url.URL, bool) { return nil, false },
			},
			setupCtx: func() context.Context {
				return models.UserToCtx(t.Context(), &models.User{})
			},
			tests: func(t *testing.T, doc *goquery.Document) {
				assert.True(t, strings.TrimSpace(doc.Find("#page-heading").Text()) == "Editing Test")
				assert.Equal(t, doc.Find("input[value^='Test']").Length(), 1)
			},
		},
		{
			name: "with article filtering",
			request: &models.FeedSubscriptionRequest{
				Customisation: &models.SubscriptionCustomisation{
					Nickname: new("Test"),
				},
				ArticleFilters: &models.ArticleFilters{
					Text: new(`-foo "bar baz"`),
				},
			},
			breadcrumbs: &MoqBreadcrumbs{
				PreviousFunc: func(ctx context.Context) (*url.URL, bool) { return nil, false },
			},
			setupCtx: func() context.Context {
				return models.UserToCtx(t.Context(), &models.User{})
			},
			tests: func(t *testing.T, doc *goquery.Document) {
				assert.True(t, strings.TrimSpace(doc.Find("#page-heading").Text()) == "Editing Test")
				assert.Equal(t, doc.Find("input[value^='Test']").Length(), 1)
				assert.True(t, doc.Find("#article-text-filters").Text() == `-foo "bar baz"`)
			},
		},
		{
			name: "with categories",
			request: &models.FeedSubscriptionRequest{
				Customisation: &models.SubscriptionCustomisation{
					Nickname:            new("Test"),
					Categories:          []models.Category{"Pop Culture", "Events", "Custom"},
					SuggestedCategories: []models.Category{"Suggested1"},
				},
			},
			breadcrumbs: &MoqBreadcrumbs{
				PreviousFunc: func(ctx context.Context) (*url.URL, bool) { return nil, false },
			},
			setupCtx: func() context.Context {
				return models.UserToCtx(t.Context(), &models.User{})
			},
			tests: func(t *testing.T, doc *goquery.Document) {
				assert.True(t, strings.TrimSpace(doc.Find("#page-heading").Text()) == "Editing Test")
				assert.Equal(t, doc.Find("input[value^='Test']").Length(), 1)
				assert.Equal(t, doc.Find(`input[type="checkbox"][value="Pop Culture"][checked]`).Length(), 1)
				assert.Equal(t, doc.Find(`input[type="checkbox"][value="Events"][checked]`).Length(), 1)
				assert.Equal(t, doc.Find(`input[type="checkbox"][value="Custom"][checked]`).Length(), 1)
				assert.Equal(t, doc.Find(`input[type="checkbox"][value="Suggested1"]`).Length(), 1)
			},
		},
		{
			name: "with back navigation",
			request: &models.FeedSubscriptionRequest{
				Customisation: &models.SubscriptionCustomisation{
					Nickname: new("Test"),
				},
			},
			breadcrumbs: &MoqBreadcrumbs{
				PreviousFunc: func(ctx context.Context) (*url.URL, bool) {
					prevURL, _ := url.Parse("/custom/back")
					return prevURL, true
				},
			},
			setupCtx: func() context.Context {
				return models.UserToCtx(t.Context(), &models.User{})
			},
			tests: func(t *testing.T, doc *goquery.Document) {
				assert.Equal(t, doc.Find("button[hx-get^='/custom/back']").Length(), 1)
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ctx := tc.setupCtx()
			doc := render(t, ctx, templates.EditFeedSubscription(tc.request, tc.breadcrumbs))
			tc.tests(t, doc)
		})
	}
}

func TestAddSearchSubscription(t *testing.T) {
	assert := assert.New(t)

	tests := []struct {
		name        string
		request     *models.SearchSubscriptionRequest
		breadcrumbs templates.Breadcrumbs
		setupCtx    func() context.Context
		tests       func(t *testing.T, doc *goquery.Document)
	}{
		{
			name: "no search",
			request: &models.SearchSubscriptionRequest{
				Customisation: &models.SubscriptionCustomisation{},
			},
			breadcrumbs: &MoqBreadcrumbs{
				PreviousFunc: func(ctx context.Context) (*url.URL, bool) { return nil, false },
			},
			setupCtx: func() context.Context {
				return models.UserToCtx(t.Context(), &models.User{})
			},
			tests: func(t *testing.T, doc *goquery.Document) {
				assert.True(strings.TrimSpace(doc.Find("#page-heading").Text()) == "Add a Search Subscription")
				assert.Equal(doc.Find("form[hx-post^='/subscriptions/add/search']").Length(), 1)
			},
		},
		{
			name: "with search",
			request: &models.SearchSubscriptionRequest{
				Customisation: &models.SubscriptionCustomisation{},
				Search: models.SearchRequest{
					Text: `-foo "bar baz"`,
				},
			},
			breadcrumbs: &MoqBreadcrumbs{
				PreviousFunc: func(ctx context.Context) (*url.URL, bool) { return nil, false },
			},
			setupCtx: func() context.Context {
				return models.UserToCtx(t.Context(), &models.User{})
			},
			tests: func(t *testing.T, doc *goquery.Document) {
				assert.True(strings.TrimSpace(doc.Find("#page-heading").Text()) == "Add a Search Subscription")
				assert.True(strings.TrimSpace(doc.Find("#search-text").Text()) == `-foo "bar baz"`)
				assert.Equal(doc.Find("form[hx-post^='/subscriptions/add/search']").Length(), 1)
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ctx := tc.setupCtx()
			doc := render(t, ctx, templates.AddSearchSubscription(tc.request, tc.breadcrumbs))
			tc.tests(t, doc)
		})
	}
}

func TestEditSearchSubscription(t *testing.T) {
	assert := assert.New(t)

	tests := []struct {
		name        string
		request     *models.SearchSubscriptionRequest
		breadcrumbs templates.Breadcrumbs
		setupCtx    func() context.Context
		tests       func(t *testing.T, doc *goquery.Document)
	}{
		{
			name: "with search",
			request: &models.SearchSubscriptionRequest{
				Customisation: &models.SubscriptionCustomisation{
					Nickname: new("Test"),
				},
				Search: models.SearchRequest{
					Text:           `-foo "bar baz"`,
					SubscriptionID: new("sub_test"),
				},
			},
			breadcrumbs: &MoqBreadcrumbs{
				PreviousFunc: func(ctx context.Context) (*url.URL, bool) { return nil, false },
			},
			setupCtx: func() context.Context {
				return models.UserToCtx(t.Context(), &models.User{})
			},
			tests: func(t *testing.T, doc *goquery.Document) {
				assert.True(strings.TrimSpace(doc.Find("#page-heading").Text()) == "Editing Test")
				assert.True(strings.TrimSpace(doc.Find("#search-text").Text()) == `-foo "bar baz"`)
				assert.Equal(doc.Find("input[name='subscription_id'][value='sub_test']").Length(), 1)
				assert.Equal(doc.Find("input[name='subscription_type'][value='search']").Length(), 1)
				assert.Equal(doc.Find("form[hx-post^='/subscriptions/sub_test/edit']").Length(), 1)
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ctx := tc.setupCtx()
			doc := render(t, ctx, templates.EditSearchSubscription(tc.request, tc.breadcrumbs))
			tc.tests(t, doc)
		})
	}
}

// findHint returns the per-source search hint list containing substr so
// tests can assert its visibility for the selected source.
func findHint(t *testing.T, doc *goquery.Document, substr string) *goquery.Selection {
	t.Helper()
	var hint *goquery.Selection
	doc.Find("#add-subscription ul").Each(func(_ int, s *goquery.Selection) {
		if strings.Contains(s.Text(), substr) {
			hint = s
		}
	})
	if hint == nil {
		t.Fatalf("no search hint containing %q", substr)
	}
	return hint
}

func TestAddFeedSubscription(t *testing.T) {
	tests := []struct {
		name    string
		request *models.FeedSubscriptionRequest
		source  string
		tests   func(t *testing.T, doc *goquery.Document)
	}{
		{
			name:    "empty source defaults to web",
			request: &models.FeedSubscriptionRequest{},
			source:  "",
			tests: func(t *testing.T, doc *goquery.Document) {
				assert.Equal(t, "Add a Subscription", strings.TrimSpace(doc.Find("#page-heading").Text()))
				assert.Equal(t, "web", doc.Find("#suggestion-source option[selected]").AttrOr("value", ""))
				assert.Equal(t, 3, doc.Find("#suggestion-source option").Length())
				input := doc.Find("#add-subscription-search")
				assert.Equal(t, "Text, phrase or URL...", input.AttrOr("placeholder", ""))
				_, hasValue := input.Attr("value")
				assert.False(t, hasValue, "search should start empty")
				_, hidden := findHint(t, doc, "Foragd database").Attr("hidden")
				assert.False(t, hidden, "web hint should be visible")
				_, hidden = findHint(t, doc, "@ChannelName").Attr("hidden")
				assert.True(t, hidden, "youtube hint should be hidden")
				_, hidden = findHint(t, doc, "when:24h").Attr("hidden")
				assert.True(t, hidden, "gnews hint should be hidden")
				// Guard against Go statements between elements leaking into output.
				assert.NotContains(t, doc.Text(), "placeholder =")
			},
		},
		{
			name:    "invalid source falls back to web",
			request: &models.FeedSubscriptionRequest{},
			source:  "bogus",
			tests: func(t *testing.T, doc *goquery.Document) {
				assert.Equal(t, "web", doc.Find("#suggestion-source option[selected]").AttrOr("value", ""))
				assert.Equal(t, "Text, phrase or URL...", doc.Find("#add-subscription-search").AttrOr("placeholder", ""))
				_, hidden := findHint(t, doc, "Foragd database").Attr("hidden")
				assert.False(t, hidden, "web hint should be visible")
			},
		},
		{
			name:    "youtube source",
			request: &models.FeedSubscriptionRequest{},
			source:  "youtube",
			tests: func(t *testing.T, doc *goquery.Document) {
				assert.Equal(t, "youtube", doc.Find("#suggestion-source option[selected]").AttrOr("value", ""))
				assert.Equal(t, "YouTube", doc.Find("#suggestion-source option[value='youtube']").Text())
				assert.Equal(t, "Channel name, text or phrase...", doc.Find("#add-subscription-search").AttrOr("placeholder", ""))
				_, hidden := findHint(t, doc, "@ChannelName").Attr("hidden")
				assert.False(t, hidden, "youtube hint should be visible")
				_, hidden = findHint(t, doc, "Foragd database").Attr("hidden")
				assert.True(t, hidden, "web hint should be hidden")
				_, hidden = findHint(t, doc, "when:24h").Attr("hidden")
				assert.True(t, hidden, "gnews hint should be hidden")
			},
		},
		{
			name:    "gnews source",
			request: &models.FeedSubscriptionRequest{},
			source:  "gnews",
			tests: func(t *testing.T, doc *goquery.Document) {
				assert.Equal(t, "gnews", doc.Find("#suggestion-source option[selected]").AttrOr("value", ""))
				assert.Equal(t, "Search keywords...", doc.Find("#add-subscription-search").AttrOr("placeholder", ""))
				_, hidden := findHint(t, doc, "when:24h").Attr("hidden")
				assert.False(t, hidden, "gnews hint should be visible")
				_, hidden = findHint(t, doc, "Foragd database").Attr("hidden")
				assert.True(t, hidden, "web hint should be hidden")
				_, hidden = findHint(t, doc, "@ChannelName").Attr("hidden")
				assert.True(t, hidden, "youtube hint should be hidden")
			},
		},
		{
			name:    "prefills search from request URL",
			request: &models.FeedSubscriptionRequest{URL: "https://example.com/feed.xml"},
			source:  "web",
			tests: func(t *testing.T, doc *goquery.Document) {
				assert.Equal(t, "https://example.com/feed.xml", doc.Find("#add-subscription-search").AttrOr("value", ""))
			},
		},
		{
			name:    "search input htmx wiring",
			request: &models.FeedSubscriptionRequest{},
			source:  "web",
			tests: func(t *testing.T, doc *goquery.Document) {
				input := doc.Find("#add-subscription-search")
				assert.Equal(t, "/subscriptions/add/suggestions", input.AttrOr("hx-post", ""))
				assert.Equal(t, "#subscription-suggestions", input.AttrOr("hx-target", ""))
				assert.Equal(t, "#suggestion-source", input.AttrOr("hx-include", ""))
				assert.Equal(t, "this:replace", input.AttrOr("hx-sync", ""))
				assert.Equal(t, "#suggestions-loading", input.AttrOr("hx-indicator", ""))

				trigger := input.AttrOr("hx-trigger", "")
				// A minimum query length keeps single-character searches from firing requests.
				assert.Contains(t, trigger, "keyup[this.value.length >= 2] delay:500ms")
				assert.Contains(t, trigger, "keyup[key=='Enter' && this.value.length >= 2]")
				assert.Contains(t, trigger, "search[this.value.length >= 2]")
				// Prefilled shared links fetch regardless of length.
				assert.Contains(t, trigger, "load[this.value != '']")
				// Changing source re-runs the search instead of leaving stale results.
				assert.Contains(t, trigger, "change[this.value.length >= 2] from:#suggestion-source")
				// The `changed` modifier must not return: combined with the length
				// filter it stops recording values while the filter blocks, so
				// retyping a cleared query would never re-fetch.
				assert.NotContains(t, trigger, "changed")
			},
		},
		{
			name:    "suggestions area layout",
			request: &models.FeedSubscriptionRequest{},
			source:  "web",
			tests: func(t *testing.T, doc *goquery.Document) {
				region := doc.Find("#subscription-suggestions")
				assert.Equal(t, "polite", region.AttrOr("aria-live", ""))
				// An overflow container here would clip card tooltips and focus rings.
				assert.False(t, region.HasClass("overflow-x-auto"))
				assert.False(t, region.HasClass("mt-8"))

				// Skeleton, initial hint and results share a single top margin.
				assert.Equal(t, 1, doc.Find("div.mt-8 > #suggestions-loading").Length())
				assert.Equal(t, 1, doc.Find("div.mt-8 > #suggestions-initial").Length())
				assert.Equal(t, 1, doc.Find("div.mt-8 > #subscription-suggestions").Length())
				assert.False(t, doc.Find("#suggestions-initial").HasClass("mt-8"))
				assert.False(t, doc.Find("#suggestions-loading > div").HasClass("mt-8"))

				// Tailwind preflight hides list markers unless classes opt in.
				assert.Equal(t, 1, doc.Find("#add-subscription ol.list-inside.list-decimal").Length())

				// The no-op shrink class was removed from the source select.
				selectEl := doc.Find("#suggestion-source")
				assert.Equal(t, "suggestion_source", selectEl.AttrOr("name", ""))
				_, hasClass := selectEl.Attr("class")
				assert.False(t, hasClass)
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ctx := models.UserToCtx(t.Context(), &models.User{})
			doc := render(t, ctx, templates.AddFeedSubscription(tc.request, tc.source))
			tc.tests(t, doc)
		})
	}
}
