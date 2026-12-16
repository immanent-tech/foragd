/*
 * Copyright (c) 2026 Immanent Tech
 * SPDX-License-Identifier: AGPL-3.0-or-later
 */

package layout_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/url"
	"testing"

	"github.com/PuerkitoBio/goquery"
	"github.com/a-h/templ"
	"github.com/stretchr/testify/assert"

	"github.com/immanent-tech/foragd/models"
	"github.com/immanent-tech/foragd/web/templates/layout"
)

// render renders a component and returns a parsed DOM for assertions.
func render(t *testing.T, ctx context.Context, c templ.Component) *goquery.Document {
	t.Helper()
	var buf bytes.Buffer
	if err := c.Render(ctx, &buf); err != nil {
		t.Fatalf("render: %v", err)
	}
	doc, err := goquery.NewDocumentFromReader(&buf)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	return doc
}

func TestPageLayout(t *testing.T) {
	baseURL, err := url.Parse("http://test.com.")
	assert.NoError(t, err)
	tests := []struct {
		name    string
		options []layout.LayoutOption
		tests   func(t *testing.T, doc *goquery.Document)
		ctx     func(ctx context.Context) context.Context
	}{
		{
			name:    "internal layout",
			options: []layout.LayoutOption{layout.WithStyle(layout.Internal)},
			ctx: func(ctx context.Context) context.Context {
				return models.UserToCtx(t.Context(), &models.User{})
			},
			tests: func(t *testing.T, doc *goquery.Document) {
				if doc.Find("#page-header").Length() == 0 {
					t.Errorf("missing header")
				}
				if doc.Find("#header-user-menu").Length() == 0 {
					t.Errorf("not internal header")
				}
				if doc.Find("#page-sidebar").Length() == 0 {
					t.Errorf("missing dock")
				}
				if doc.Find("#page-dock").Length() == 0 {
					t.Errorf("missing dock")
				}
				if !doc.Find("#content").HasClass("lg:pl-36") {
					t.Errorf("missing class")
				}
			},
		},
		{
			name:    "external layout",
			options: []layout.LayoutOption{layout.WithStyle(layout.External), layout.WithBaseURL(baseURL)},
			tests: func(t *testing.T, doc *goquery.Document) {
				if doc.Find("#page-header").Length() == 0 {
					t.Errorf("missing header")
				}
				if doc.Find("#header-user-menu").Length() > 0 {
					t.Errorf("not external header")
				}
			},
		},
		{
			name:    "scroll snap layout",
			options: []layout.LayoutOption{layout.WithStyle(layout.External), layout.WithScrollSnap()},
			tests: func(t *testing.T, doc *goquery.Document) {
				content := doc.Find("#content")
				for _, class := range []string{"snap-y", "snap-proximity", "scroll-pt-16"} {
					if !content.HasClass(class) {
						t.Errorf("missing class %q", class)
					}
				}
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			if tc.ctx != nil {
				ctx = tc.ctx(ctx)
			}
			doc := render(t, ctx, layout.PageLayout(tc.options...))
			// Specific tests.
			tc.tests(t, doc)
		})
	}
}

func TestNavItems(t *testing.T) {
	items := layout.NavItems()
	assert.Len(t, items, 5)

	tests := []struct {
		name     string
		idx      int
		nav      layout.Navigation
		path     string
		label    string
		srLabel  string
		shortcut string
		key      string
		keyEvent string
		pushURL  bool
		vals     bool
		filled   bool
	}{
		{
			name: "home", idx: 0, nav: layout.NavHome,
			path: "/home", label: "Home", srLabel: "Go to Home Page",
			shortcut: "globalShortcutHome", key: "h", keyEvent: "globalShortcutHome",
			pushURL: true, filled: true,
		},
		{
			name: "subscriptions", idx: 1, nav: layout.NavSubscriptions,
			path: "/subscriptions", label: "Subscriptions", srLabel: "Go to Subscriptions",
			shortcut: "globalShortcutSubscriptions", key: "s", keyEvent: "globalShortcutSubscriptions",
			pushURL: true, vals: true,
		},
		{
			name: "articles", idx: 2, nav: layout.NavArticles,
			path: "/articles", label: "Articles", srLabel: "Go to Articles",
			shortcut: "globalShortcutArticles", key: "a", keyEvent: "globalShortcutArticles",
			pushURL: true, vals: true, filled: true,
		},
		{
			name: "favorites", idx: 3, nav: layout.NavFavorites,
			path: "/favorites", label: "Favorites", srLabel: "Go to Favorites",
			shortcut: "globalShortcutFavorites", key: "f", keyEvent: "globalShortcutFavorites",
			pushURL: true, filled: true,
		},
		{
			name: "discover", idx: 4, nav: layout.NavDiscover,
			path: "/discover", label: "Discover", srLabel: "Discover Feeds",
			shortcut: "globalShortcutDiscover", key: "n", keyEvent: "globalShortcutAdd",
			pushURL: true,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			item := items[tc.idx]
			assert.Equal(t, tc.nav, item.Nav)
			assert.Equal(t, tc.path, item.Path)
			assert.Equal(t, tc.label, item.Label)
			assert.Equal(t, tc.srLabel, item.SRLabel)
			assert.Equal(t, tc.shortcut, item.Shortcut)
			assert.Equal(t, tc.key, item.Key)
			assert.Equal(t, tc.keyEvent, item.KeyEvent)
			assert.Equal(t, tc.pushURL, item.PushURL)
			assert.Equal(t, tc.vals, item.Vals != nil)
			assert.Equal(t, tc.filled, item.Filled)
			assert.NotNil(t, item.Icon)
		})
	}
}

func TestInternalPageSideBar(t *testing.T) {
	ctx := layout.NavToCtx(t.Context(), layout.NavSubscriptions)
	doc := render(t, ctx, layout.InternalPageSideBar())

	items := doc.Find("#page-sidebar ul > li")
	assert.Equal(t, 5, items.Length())

	paths := []string{"/home", "/subscriptions", "/articles", "/favorites", "/discover"}
	labels := []string{"Home", "Subscriptions", "Articles", "Favorites", "Discover"}

	items.Each(func(i int, li *goquery.Selection) {
		link := li.Find("a")
		assert.Equal(t, 1, link.Length())
		href, ok := link.Attr("hx-get")
		assert.True(t, ok, "item %d missing hx-get", i)
		assert.Equal(t, paths[i], href)
		assert.Equal(t, labels[i], link.Find("span.not-sr-only").Text())
		assert.Equal(t, "true", link.AttrOr("hx-browser-indicator", ""))
		assert.Equal(t, "#page-sidebar:drop", link.AttrOr("hx-sync", ""))
		assert.Equal(t, "innerMorph show:top transition:true", link.AttrOr("hx-swap", ""))
		// One glyph icon per item.
		assert.Equal(t, 1, li.Find("svg").Length())
	})

	// hx-trigger, hx-vals and hx-push-url vary per item.
	assert.Equal(t, "click,globalShortcutHome", items.Eq(0).Find("a").AttrOr("hx-trigger", ""))
	_, ok := items.Eq(1).Find("a").Attr("hx-vals")
	assert.True(t, ok, "subscriptions should send hx-vals")
	_, ok = items.Eq(2).Find("a").Attr("hx-vals")
	assert.True(t, ok, "articles should send hx-vals")
	_, ok = items.Eq(0).Find("a").Attr("hx-vals")
	assert.False(t, ok, "home should not send hx-vals")
	assert.Equal(t, "true", items.Eq(0).Find("a").AttrOr("hx-push-url", ""))
	assert.Equal(t, "true", items.Eq(3).Find("a").AttrOr("hx-push-url", ""))
	assert.Equal(t, "true", items.Eq(4).Find("a").AttrOr("hx-push-url", ""))
	_, ok = items.Eq(1).Find("a").Attr("hx-push-url")
	assert.True(t, ok, "subscriptions should push url")

	// hx-vals carries the default list filters as JSON.
	vals := items.Eq(1).Find("a").AttrOr("hx-vals", "")
	assert.True(t, json.Valid([]byte(vals)), "hx-vals should be valid JSON")

	// Alt+<key> hyperscript, per item. Discover intentionally fires the
	// global add shortcut.
	assert.Contains(
		t,
		items.Eq(0).Find("a").AttrOr("_", ""),
		"key is 'h' and event.altKey then send globalShortcutHome end",
	)
	assert.Contains(
		t,
		items.Eq(4).Find("a").AttrOr("_", ""),
		"key is 'n' and event.altKey then send globalShortcutAdd end",
	)
}

func TestInternalPageSideBarActive(t *testing.T) {
	items := layout.NavItems()
	for _, nav := range []layout.Navigation{
		layout.NavHome, layout.NavSubscriptions, layout.NavArticles,
		layout.NavFavorites, layout.NavDiscover,
	} {
		t.Run(string(nav), func(t *testing.T) {
			ctx := layout.NavToCtx(t.Context(), nav)
			doc := render(t, ctx, layout.InternalPageSideBar())
			li := doc.Find("#page-sidebar ul > li")
			assert.Equal(t, 5, li.Length())
			for i := range items {
				class := li.Eq(i).AttrOr("class", "")
				if items[i].Nav == nav {
					assert.Contains(t, class, "bg-primary/25", "item %d should be active", i)
					assert.Contains(t, class, "border-l-4", "item %d should be active", i)
				} else {
					assert.NotContains(t, class, "bg-primary/25", "item %d should not be active", i)
				}
			}
		})
	}
}

func TestInternalPageDock(t *testing.T) {
	ctx := layout.NavToCtx(t.Context(), layout.NavFavorites)
	doc := render(t, ctx, layout.InternalPageDock())

	links := doc.Find("#page-dock > a")
	assert.Equal(t, 5, links.Length())

	items := layout.NavItems()
	links.Each(func(i int, link *goquery.Selection) {
		assert.Equal(t, items[i].Path, link.AttrOr("hx-get", ""))
		assert.Equal(t, items[i].Label, link.Find("span.dock-label").Text())
		// The dock always pushes its URL and never sends list vals.
		assert.Equal(t, "true", link.AttrOr("hx-push-url", ""))
		_, ok := link.Attr("hx-vals")
		assert.False(t, ok, "dock item %d should not send hx-vals", i)
		assert.Equal(t, "#page-dock:drop", link.AttrOr("hx-sync", ""))
		assert.Equal(t, "innerMorph transition:true show:top", link.AttrOr("hx-swap", ""))
		assert.Equal(t, 1, link.Find("svg").Length())
	})

	// Favorites is the active dock item.
	for i := range items {
		class := links.Eq(i).AttrOr("class", "")
		if items[i].Nav == layout.NavFavorites {
			assert.Contains(t, class, "bg-primary/25")
		} else {
			assert.NotContains(t, class, "bg-primary/25")
		}
	}
}

func TestNavSidebarDockParity(t *testing.T) {
	// Both surfaces render the same items, in the same order, with the same
	// labels and paths.
	ctx := t.Context()
	sidebar := render(t, ctx, layout.InternalPageSideBar())
	dock := render(t, ctx, layout.InternalPageDock())

	sidebarItems := sidebar.Find("#page-sidebar ul > li")
	dockLinks := dock.Find("#page-dock > a")
	assert.Equal(t, dockLinks.Length(), sidebarItems.Length())

	dockLinks.Each(func(i int, link *goquery.Selection) {
		assert.Equal(t, sidebarItems.Eq(i).Find("a").AttrOr("hx-get", ""), link.AttrOr("hx-get", ""))
		assert.Equal(t, sidebarItems.Eq(i).Find("span.not-sr-only").Text(), link.Find("span.dock-label").Text())
	})
}
