/*
 * Copyright (c) 2026 Immanent Tech
 * SPDX-License-Identifier: AGPL-3.0-or-later
 */

package handlers

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/a-h/templ"
	"github.com/immanent-tech/go-base/pkg/htmx"
	"github.com/immanent-tech/go-base/pkg/templx"
	"github.com/indaco/teseo/opengraph"
	"github.com/indaco/teseo/schemaorg"
	slogctx "github.com/veqryn/slog-context"

	"github.com/immanent-tech/foragd/web/templates"
	"github.com/immanent-tech/foragd/web/templates/components"
	"github.com/immanent-tech/foragd/web/templates/element"
	"github.com/immanent-tech/foragd/web/templates/layout"
)

type pageMetadata struct {
	Title       pageTitle
	Description string
	Path        string
	ImagePath   string
	baseURL     *url.URL
}

func (m pageMetadata) CanonicalLink() string {
	return m.baseURL.JoinPath(m.Path).String()
}

func (m pageMetadata) OpengraphData() *opengraph.WebSite {
	return opengraph.NewWebSite(
		m.Title.String(),
		m.baseURL.Clone().JoinPath(m.Path).String(),
		m.Description,
		m.baseURL.Clone().JoinPath(m.ImagePath).String(),
	)
}

func (m pageMetadata) JSONLD() *schemaorg.WebPage {
	return schemaorg.NewWebPage(
		m.baseURL.Clone().JoinPath(m.Path).String(),
		m.Title.Summary,
		m.Title.Description,
		m.Description,
		"",
		"",
		"en",
		m.baseURL.String(),
		"",
		m.baseURL.Clone().JoinPath(m.ImagePath).String(),
		"",
		"",
	)
}

type pageServices struct {
	appCfg      AppConfig
	sessionMgr  SessionManager
	breadcrumbs Breadcrumbs
}

type pageTitle struct {
	Summary     string
	Description string
	Date        string
}

func (t pageTitle) String() string {
	if t.Summary == "" {
		return ""
	}
	var title strings.Builder
	title.WriteString(t.Summary)
	if t.Description != "" {
		title.WriteString(": ")
		title.WriteString(t.Description)
	}
	if t.Date != "" {
		title.WriteString(" (")
		title.WriteString(t.Date)
		title.WriteString(")")
	}
	title.WriteString(" | ")
	title.WriteString("Foragd")
	return title.String()
}

type Page struct {
	pageMetadata
	pageServices

	fragment templx.FragmentKey
	nav      layout.Navigation
	template templ.Component
}

var _ templates.Page = (*Page)(nil)

func (m *Manager) NewPage(path string, options ...PageOption) *Page {
	page := &Page{
		pageMetadata: pageMetadata{
			Path:      path,
			baseURL:   m.AppConfig.GetBaseURL().Clone(),
			ImagePath: "/images/logo-vertical-light.webp",
		},
		pageServices: m.NewPageServices(),
		fragment:     layout.ContentFragment,
	}
	for option := range slices.Values(options) {
		option(page)
	}
	return page
}

// GetTitle returns the fully rendered title for the page.
func (p Page) GetTitle() string {
	return p.Title.String()
}

// GetDescription returns the metadata description of the page.
func (p Page) GetDescription() string {
	return p.pageMetadata.Description
}

// GetTemplate returns the [templ.Component] template for the page. This template will be wrapped for full page
// rendering.
func (p Page) GetTemplate() templ.Component {
	return p.template
}

// GetBaseURL returns the base URL (i.e., site URL) of the page.
func (p Page) GetBaseURL() *url.URL {
	return p.appCfg.GetBaseURL().Clone()
}

// GetPageTheme returns the current theme set by the user, falling back to the default.
//
// Note: the request context must carry scs session data (i.e., the route is wrapped in the session
// middleware). scs.SessionManager.Get panics when session data is absent from the context — a nil manager
// check cannot guard against that, and all pages are created via Manager.NewPage which always supplies one.
func (p Page) GetPageTheme(ctx context.Context) string {
	if theme, ok := p.sessionMgr.Get(ctx, "theme").(string); ok {
		return theme
	}
	return templates.DefaultTheme
}

// GetPageFontStyle returns the current font style set by the user, falling back to the default.
// See [Page.GetPageTheme] for the session middleware precondition.
func (p Page) GetPageFontStyle(ctx context.Context) string {
	if style, ok := p.sessionMgr.Get(ctx, "font-style").(string); ok {
		return style
	}
	return templates.DefaultFontStyle
}

func (p Page) FullResponse(res http.ResponseWriter, req *http.Request) {
	ctx := slogctx.With(req.Context(), slog.String("render", "full"))
	ctx = layout.NavToCtx(ctx, p.nav)
	if p.template != nil {
		// Render a default full response.
		templ.Handler(templates.CreatePage(p)).ServeHTTP(res, req.WithContext(ctx))
		return
	}
	slogctx.Warn(ctx, "FullResponse called but no template for page")
	res.WriteHeader(http.StatusNoContent)
}

func (p Page) PartialResponse(res http.ResponseWriter, req *http.Request) {
	ctx := slogctx.With(req.Context(), slog.String("render", "partial"))
	ctx = layout.NavToCtx(ctx, p.nav)
	if p.template != nil {
		// Render the partial as a single component: the head update, the page content fragment and (where
		// navigation is enabled) the sidebar and dock. Rendering through a single handler means a single
		// buffer and a single write, and makes the response atomic: if any component fails to render,
		// nothing is written to the client.
		content := templ.ComponentFunc(func(ctx context.Context, w io.Writer) error {
			return templ.RenderFragments(ctx, w, p.template, p.fragment)
		})
		parts := []templ.Component{
			templates.UpdateHead(p),
			content,
		}
		if p.nav != "" {
			parts = append(parts,
				layout.InternalPageSideBar(element.WithHXSwapOOB("outerMorph")),
				layout.InternalPageDock(element.WithHXSwapOOB("outerMorph")),
			)
		}
		templ.Handler(templ.Join(parts...)).ServeHTTP(res, req.WithContext(ctx))
		return
	}
	slogctx.Warn(ctx, "PartialResponse called but no template for page")
	res.WriteHeader(http.StatusNoContent)
}

func (p Page) Handle() http.HandlerFunc {
	return func(res http.ResponseWriter, req *http.Request) {
		ctx, span := tracer.Start(req.Context(), "pageRender")
		defer span.End()

		switch {
		case !htmx.IsHTMX(req) || htmx.IsHistoryRestoreRequest(req): // Non-HTMX or HistoryRestoreRequests render a full-page.
			p.FullResponse(res, req.WithContext(ctx))
		default: // HTMX request renders partial content.
			p.PartialResponse(res, req.WithContext(ctx))
		}
	}
}

// ToJsonLd returns the JSON-LD schema for the page as a [templ.Component].
func (p Page) ToJsonLd() templ.Component {
	if jsonLD := p.JSONLD(); jsonLD != nil {
		return jsonLD.ToJsonLd()
	}
	return nil
}

// ToMetaTags returns the OpenGraph data for the page as a [templ.Component].
func (p Page) ToMetaTags() templ.Component {
	if og := p.OpengraphData(); og != nil {
		return og.ToMetaTags()
	}
	return components.SiteOG(p.appCfg.GetBaseURL())
}

// PageOption is a functional option applied to a page.
type PageOption func(*Page)

func WithSummary(summary string) PageOption {
	return func(p *Page) {
		p.Title.Summary = summary
	}
}

func WithDescription(description string) PageOption {
	return func(p *Page) {
		p.Title.Description = description
	}
}

func WithDate(date string) PageOption {
	return func(p *Page) {
		p.Title.Date = date
	}
}

func WithMetadataDescription(description string) PageOption {
	return func(p *Page) {
		p.pageMetadata.Description = description
	}
}

func WithNavigation(nav layout.Navigation) PageOption {
	return func(p *Page) {
		p.nav = nav
	}
}

func WithTemplate(template templ.Component) PageOption {
	return func(p *Page) {
		p.template = template
	}
}

// Partial represents a partial template. Partial templates do not render a full page.
type Partial struct {
	pageServices
	pageTitle

	fragments []templx.FragmentKey
	template  templ.Component
}

// NewPartial creates a new [Partial] that will render a partial template.
func (m *Manager) NewPartial(template templ.Component, options ...PartialOption) *Partial {
	partial := &Partial{
		pageServices: m.NewPageServices(),
		template:     template,
	}
	for option := range slices.Values(options) {
		option(partial)
	}
	return partial
}

func (p Partial) GetTitle() string {
	return p.pageTitle.String()
}

// Handle renders the [Partial] to the response. If the request is not HTMX-based, it returns
// [http.StatusNotAcceptable]. Otherwise the template is rendered (or the specified fragments of the template are
// rendered).
func (p Partial) Handle() http.HandlerFunc {
	return func(res http.ResponseWriter, req *http.Request) {
		ctx, span := tracer.Start(req.Context(), "partialRender")
		defer span.End()

		switch {
		case !htmx.IsHTMX(req) || htmx.IsHistoryRestoreRequest(req): // Non-HTMX or HistoryRestoreRequests render a full-page.
			// If the request is not a HTMX request, return 406: Not Acceptable.
			slogctx.Warn(ctx, "Partial render requested but not a HTMX request.")
			res.WriteHeader(http.StatusNotAcceptable)
			return
		default: // HTMX request renders partial content.
			if len(p.fragments) > 0 {
				ids := make([]any, len(p.fragments))
				for i, fragment := range p.fragments {
					ids[i] = fragment
				}
				templ.Handler(p.template, templ.WithFragments(ids...)).
					ServeHTTP(res, req.WithContext(ctx))
			} else {
				templ.Handler(p.template).ServeHTTP(res, req.WithContext(ctx))
			}
			if title := p.GetTitle(); title != "" {
				templ.Handler(templates.Title(p.GetTitle())).ServeHTTP(res, req.WithContext(ctx))
			}
		}
	}
}

// PartialOption is a functional option applied to a partial.
type PartialOption func(*Partial)

// WithTitleUpdate option will cause the page title to update with the given [pageTitle].
func WithTitleUpdate(title pageTitle) PartialOption {
	return func(p *Partial) {
		p.pageTitle = title
	}
}

// WithFragments option will only render the given fragment from the template.
func WithFragments(fragment ...templx.FragmentKey) PartialOption {
	return func(p *Partial) {
		p.fragments = fragment
	}
}
