/*
 * Copyright (c) 2026 Immanent Tech
 * SPDX-License-Identifier: AGPL-3.0-or-later
 */

package layout

import (
	"context"

	"github.com/a-h/templ"
	tablerfilled "github.com/dimmerz92/go-icons/tabler-filled"
	tableroutline "github.com/dimmerz92/go-icons/tabler-outline"

	"github.com/immanent-tech/foragd/models"
)

const (
	NavHome          Navigation = "home"
	NavSubscriptions Navigation = "subscriptions"
	NavArticles      Navigation = "articles"
	NavFavorites     Navigation = "favorites"
	NavDiscover      Navigation = "discover"
)

// Navigation reflects what navigation marker the current page should be placed under.
type Navigation string

const (
	navCtxKey contextKey = "navigation"
)

type contextKey string

func NavToCtx(ctx context.Context, nav Navigation) context.Context {
	return context.WithValue(ctx, navCtxKey, nav)
}

func NavFromCtx(ctx context.Context) Navigation {
	nav, ok := ctx.Value(navCtxKey).(Navigation)
	if !ok {
		return ""
	}
	return nav
}

// NavItem is one entry in the primary navigation. The desktop sidebar and the
// mobile dock are both rendered from NavItems, so a new page joins the
// navigation by appending a single item here.
type NavItem struct {
	// Nav is the navigation this item marks active on its own page.
	Nav Navigation
	// Path is the URL the link requests, e.g. "/home".
	Path string
	// Label is the visible link text, e.g. "Home".
	Label string
	// SRLabel is the screen-reader-only link description, e.g. "Go to Home Page".
	SRLabel string
	// Shortcut is the custom event the sidebar link listens for, without the
	// "click," prefix, e.g. "globalShortcutHome".
	Shortcut string
	// Key is the keyboard shortcut character: Alt+Key fires KeyEvent, e.g. "h".
	Key string
	// KeyEvent is the custom event fired by Alt+Key. Every item fires its own
	// Shortcut, except Discover, whose Alt+N fires the global add shortcut.
	KeyEvent string
	// PushURL renders hx-push-url="true" on the sidebar link. The dock always
	// pushes its URL and ignores this.
	PushURL bool
	// Vals, when non-nil, renders as hx-vals on the sidebar link: the default
	// list filters used by the Subscriptions and Articles views.
	Vals any
	// Filled marks a filled glyph, which takes fill-base-content instead of
	// text-base-content.
	Filled bool
	// Icon renders the item's glyph.
	Icon func(attrs ...templ.Attributes) templ.Component
}

// NavItems returns the primary navigation items in display order.
func NavItems() []NavItem {
	// The list views share one set of default filters, sent as hx-vals.
	filters := models.NewListFilters()
	return []NavItem{
		{
			Nav:      NavHome,
			Path:     "/home",
			Label:    "Home",
			SRLabel:  "Go to Home Page",
			Shortcut: "globalShortcutHome",
			Key:      "h",
			KeyEvent: "globalShortcutHome",
			PushURL:  true,
			Filled:   true,
			Icon:     tablerfilled.Home,
		},
		{
			Nav:      NavSubscriptions,
			Path:     "/subscriptions",
			Label:    "Subscriptions",
			SRLabel:  "Go to Subscriptions",
			Shortcut: "globalShortcutSubscriptions",
			Key:      "s",
			KeyEvent: "globalShortcutSubscriptions",
			Vals:     filters,
			PushURL:  true,
			Icon:     tableroutline.Rss,
		},
		{
			Nav:      NavArticles,
			Path:     "/articles",
			Label:    "Articles",
			SRLabel:  "Go to Articles",
			Shortcut: "globalShortcutArticles",
			Key:      "a",
			KeyEvent: "globalShortcutArticles",
			Vals:     filters,
			PushURL:  true,
			Filled:   true,
			Icon:     tablerfilled.FileRss,
		},
		{
			Nav:      NavFavorites,
			Path:     "/favorites",
			Label:    "Favorites",
			SRLabel:  "Go to Favorites",
			Shortcut: "globalShortcutFavorites",
			Key:      "f",
			KeyEvent: "globalShortcutFavorites",
			PushURL:  true,
			Filled:   true,
			Icon:     tablerfilled.Heart,
		},
		{
			Nav:      NavDiscover,
			Path:     "/discover",
			Label:    "Discover",
			SRLabel:  "Discover Feeds",
			Shortcut: "globalShortcutDiscover",
			Key:      "n",
			KeyEvent: "globalShortcutAdd",
			PushURL:  true,
			Icon:     tableroutline.WorldSearch,
		},
	}
}

// IconClass returns the glyph classes for the item at the given size, e.g.
// "size-8". Filled glyphs are colored with fill-base-content, outlined ones
// with text-base-content.
func (i NavItem) IconClass(size string) string {
	color := "text-base-content"
	if i.Filled {
		color = "fill-base-content"
	}
	return size + " shrink-0 " + color +
		" transition-transform duration-150 ease-in-out" +
		" group-hover:scale-[1.05] group-active:scale-[0.9]"
}

// LinkAttrs returns the optional attributes for the sidebar link: hx-vals
// when the item carries filter values, hx-push-url when it updates the
// browser URL. The dock always pushes its URL and never sends vals.
func (i NavItem) LinkAttrs() templ.Attributes {
	attrs := templ.Attributes{}
	if i.Vals != nil {
		if vals, err := templ.JSONString(i.Vals); err == nil {
			attrs["hx-vals"] = vals
		}
	}
	if i.PushURL {
		attrs["hx-push-url"] = "true"
	}
	return attrs
}
