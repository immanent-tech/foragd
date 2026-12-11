/*
 * Copyright (c) 2026 Immanent Tech
 * SPDX-License-Identifier: AGPL-3.0-or-later
 */

package layout

import (
	"net/url"

	"github.com/a-h/templ"
	"github.com/immanent-tech/go-base/pkg/htmx"
	"github.com/immanent-tech/go-base/pkg/templx"
)

const (
	// ContentID is the ID attribute value of the main content of the page.
	ContentID = htmx.ID("content")
	// ModalContainerID is the ID attribute value of element that can show modals.
	ModalContainerID = htmx.ID("modals")
)

const (
	// BodyFragment is a fragment key pointing to tbe body section of a page.
	BodyFragment templx.FragmentKey = "body"
	// ContentFragment is a fragment key pointing to the main content of a page.
	ContentFragment templx.FragmentKey = "content"
	// PaginateFragment is a fragment key pointing to the content to render when paginating.
	PaginateFragment templx.FragmentKey = "paginate"
)

const (
	External Style = "external"
	Internal Style = "internal"
)

type Style string

type Options struct {
	Style   Style
	Content templ.Component
	BaseURL *url.URL

	// ScrollSnap makes the main content area a vertical scroll-snap container.
	// Use on pages built from full-viewport sections; those sections should
	// carry scroll-snap-align (snap-start) themselves.
	ScrollSnap bool
}

type LayoutOption func(*Options)

// WithScrollSnap opts the main content area into vertical scroll snapping.
func WithScrollSnap() LayoutOption {
	return func(o *Options) {
		o.ScrollSnap = true
	}
}

func WithStyle(style Style) LayoutOption {
	return func(o *Options) {
		o.Style = style
	}
}

func WithContent(content templ.Component) LayoutOption {
	return func(o *Options) {
		o.Content = content
	}
}

func WithBaseURL(baseURL *url.URL) LayoutOption {
	return func(o *Options) {
		o.BaseURL = baseURL
	}
}
