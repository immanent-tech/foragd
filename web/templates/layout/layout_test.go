/*
 * Copyright (c) 2026 Immanent Tech
 * SPDX-License-Identifier: AGPL-3.0-or-later
 */

package layout_test

import (
	"bytes"
	"context"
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
