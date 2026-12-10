// Copyright 2026 Joshua Rich <joshua.rich@gmail.com>.
// SPDX-License-Identifier: 	AGPL-3.0-or-later

package handlers

import (
	"net/http"

	"github.com/immanent-tech/foragd/models"
	"github.com/immanent-tech/foragd/web/templates"
	"github.com/immanent-tech/foragd/web/templates/layout"
)

type NotFoundPage struct {
	*Page
}

// HandleNotFound handles showing a page for a 404 response.
func (m *Manager) HandleNotFound() http.HandlerFunc {
	return func(res http.ResponseWriter, req *http.Request) {
		page := &NotFoundPage{
			Page: m.NewPage(req.URL.Path,
				WithSummary("Not Found"),
				WithDescription("Could not find the requested page"),
			),
		}

		var layoutStyle layout.Style
		switch {
		case models.UserFromCtx(req.Context()) != nil:
			layoutStyle = layout.Internal
		default:
			layoutStyle = layout.External
		}
		page.template = layout.PageLayout(
			layout.WithStyle(layoutStyle),
			layout.WithContent(templates.NotFound()),
		)
		res.Header().Set("Cache-Control", "no-store")
		res.WriteHeader(http.StatusNotFound)
		page.Handle().ServeHTTP(res, req)
	}
}
