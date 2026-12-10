// Copyright 2026 Joshua Rich <joshua.rich@gmail.com>.
// SPDX-License-Identifier: 	AGPL-3.0-or-later

package handlers

import (
	"net/http"

	"github.com/immanent-tech/foragd/models"
	"github.com/immanent-tech/foragd/web/templates"
	"github.com/immanent-tech/foragd/web/templates/layout"
)

type Discover struct {
	*Page
}

func (m *Manager) HandleDiscover(
	subSvc SubscriptionsService,
	userSvc UserService,
	emailSender EmailSender,
) http.HandlerFunc {
	page := &Discover{
		Page: m.NewPage("/discover",
			WithSummary("Discover feeds"),
			WithDescription("Browse by category or search feeds from the Foragd database"),
			WithNavigation(layout.NavDiscover),
		),
	}
	return m.ValidateSubscriptionLimits(userSvc, subSvc, emailSender)(
		http.HandlerFunc(func(res http.ResponseWriter, req *http.Request) {
			request, err := parseForm[*models.SuggestFeedsRequest](req)
			if err != nil {
				m.HandleInternalError(http.StatusUnprocessableEntity, err).ServeHTTP(res, req)
				return
			}

			page.template = templates.Discover(request)
			page.Handle().ServeHTTP(res, req)
		}),
	).ServeHTTP
}

func (m *Manager) HandleDiscoverSuggestions(feedSvc FeedService) http.HandlerFunc {
	return func(res http.ResponseWriter, req *http.Request) {
		request, err := parseForm[*models.SuggestFeedsRequest](req)
		if err != nil {
			m.HandleInternalError(http.StatusUnprocessableEntity, err).ServeHTTP(res, req)
			return
		}
		results, err := feedSvc.SuggestFeeds(req.Context(), request)
		if err != nil {
			m.HandleInternalError(http.StatusUnprocessableEntity, err).ServeHTTP(res, req)
			return
		}
		m.NewPartial(templates.DiscoverSuggestions(*results)).Handle().ServeHTTP(res, req)
	}
}
