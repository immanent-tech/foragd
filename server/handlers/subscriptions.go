// Copyright 2025 Joshua Rich <joshua.rich@gmail.com>.
// SPDX-License-Identifier: 	AGPL-3.0-or-later

package handlers

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	slogctx "github.com/veqryn/slog-context"
	"github.com/zeebo/xxh3"

	"github.com/immanent-tech/go-base/pkg/htmx"
	"github.com/immanent-tech/go-base/pkg/templx"
	"github.com/immanent-tech/go-base/server/forms"

	"github.com/immanent-tech/go-base/validation"

	"github.com/immanent-tech/foragd/models"
	"github.com/immanent-tech/foragd/providers/ollama"
	"github.com/immanent-tech/foragd/service"
	"github.com/immanent-tech/foragd/web/templates"
	"github.com/immanent-tech/foragd/web/templates/element"
	"github.com/immanent-tech/foragd/web/templates/layout"
	"github.com/immanent-tech/foragd/web/templates/partials"
)

// AllSubscriptionsCtx retrieves the subscription matching the URL param and stores it in the context.
func (m *Manager) AllSubscriptionsCtx(svc SubscriptionsService) func(next http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(res http.ResponseWriter, req *http.Request) {
			subscriptions, err := svc.GetAllSubscriptions(req.Context())
			if err != nil && !errors.Is(err, models.ErrNotFound) {
				m.HandleInternalError(
					http.StatusInternalServerError,
					fmt.Errorf("get all user subscriptions: %w", err),
				).ServeHTTP(res, req)
				return
			}
			ctx := models.SubscriptionsToCtx(req.Context(), subscriptions)
			if err := svc.UpdateSubscriptionDynamicInfo(ctx, subscriptions); err != nil {
				slogctx.Warn(req.Context(), "Could not update subscription dynamic info.",
					slog.Any("error", err))
			}
			next.ServeHTTP(res, req.WithContext(ctx))
		})
	}
}

// SubscriptionCtx retrieves the subscription matching the URL param and stores it in the context.
func (m *Manager) SubscriptionCtx(svc SubscriptionsService) func(next http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(res http.ResponseWriter, req *http.Request) {
			id := chi.URLParam(req, "subscriptionID")
			subscription, err := svc.GetSubscription(req.Context(), id)
			if err != nil {
				m.HandleInternalError(
					http.StatusUnprocessableEntity,
					fmt.Errorf("fetch subscription %s details: %w", id, err),
				).ServeHTTP(res, req)
				return
			}
			if subscription == nil {
				m.HandleInternalError(
					http.StatusNotFound,
					fmt.Errorf("fetch subscription %s: not found", id),
				).ServeHTTP(res, req)
				return
			}
			ctx := models.SubscriptionToCtx(req.Context(), subscription)
			next.ServeHTTP(res, req.WithContext(ctx))
		})
	}
}

// ListSubscriptions holds data for generating the subscriptions list page.
type ListSubscriptions struct {
	*Page
}

// HandleListSubscriptions handles displaying a list of subscriptions.
func (m *Manager) HandleListSubscriptions(subSvc SubscriptionsService) http.HandlerFunc {
	return func(res http.ResponseWriter, req *http.Request) {
		user, subscriptions, err := m.getAuthenticatedUserAndSubscriptions(req)
		if err != nil {
			if err.Error() == "unauthorized" {
				http.Redirect(res, req, "/login", http.StatusSeeOther)
				return
			}
			m.HandleInternalError(
				http.StatusInternalServerError,
				fmt.Errorf("get auth context: %w", err),
			).ServeHTTP(res, req)
			return
		}
		filters := ListFiltersFromCtx(req.Context())

		// If the user has requested to hide grouped subscriptions, filter those out.
		hiddenSubscriptions := make([]models.SubscriptionID, 0)
		if user.GetSettings().HideGrouped {
			for subscription := range slices.Values(subscriptions.FilterByType(models.SubscriptionTypeGroup)) {
				hiddenSubscriptions = append(hiddenSubscriptions, subscription.GroupData.GetGroupedSubscriptionIDs()...)
			}
		}
		subscriptions = subscriptions.ExcludeIDs(hiddenSubscriptions...)

		// Get subscriptions with filters applied.
		var pagination models.Pagination
		subscriptions, pagination = subscriptions.
			FilterByView(filters.GetView()).
			FilterByCategories(filters.GetCategories()...).
			FilterByLanguage(filters.GetLanguage()).
			FilterByIDs(filters.GetSubscriptions()...).
			Sort(filters.GetSort()).
			Paginate(filters)

		// Get latest articles for subscriptions.
		if len(subscriptions) > 0 {
			subSvc.GetLatestArticles(req.Context(), filters.GetView(), subscriptions)
		}

		// Create a response object
		response := &models.ListSubscriptionsResponse{
			Filters:       *filters,
			Subscriptions: subscriptions,
		}
		// Update filters in response.
		response.Filters.From = pagination.From
		// if filters.UpTo != nil {
		// 	response.Filters.UpTo = nil
		// }

		page := &ListSubscriptions{
			Page: m.NewPage("/subscriptions",
				WithSummary("Subscriptions"),
				WithDescription(string(response.Filters.GetView())+" | "+response.Filters.GetSort().String()),
				WithTemplate(templates.ListSubscriptions(response)),
			),
		}

		// Choose rendering method based on method (get = page, post = partial).
		switch req.Method {
		case http.MethodGet:
			page.nav = layout.NavSubscriptions
			page.Handle().ServeHTTP(res, req)
		case http.MethodPost:
			page.fragment = layout.PaginateFragment
			// Render new subscription cards.
			page.PartialResponse(res, req)
		}
	}
}

// HandleListSubscriptionsUpdates handles checking for any updates and notifying the user.
func (m *Manager) HandleListSubscriptionsUpdates(itemSvc ItemService) http.HandlerFunc {
	return func(res http.ResponseWriter, req *http.Request) {
		filters := ListFiltersFromCtx(req.Context())

		// Don't bother calculating updates if user is not viewing unread items.
		if filters.GetView() != models.ViewUnread {
			res.WriteHeader(http.StatusNoContent)
			return
		}

		allSubscriptions := models.SubscriptionsFromCtx(req.Context())
		if allSubscriptions == nil {
			slogctx.FromCtx(req.Context()).Error("Get all subscriptions failed.",
				slog.Any("error", models.ErrCtxValueNotFound),
			)
			res.WriteHeader(http.StatusNoContent)
			return
		}

		// Apply all base filtering and sorting.
		subscriptions := allSubscriptions.
			FilterByView(filters.GetView()).
			FilterByCategories(filters.GetCategories()...).
			FilterByIDs(filters.GetSubscriptions()...)
		if len(subscriptions) == 0 {
			res.WriteHeader(http.StatusNoContent)
			return
		}

		// Reset filters fields for searching items.
		filters.Category = nil
		filters.Language = nil

		// Count items matching.
		updateCount, err := itemSvc.CountArticles(req.Context(), filters)
		if err != nil {
			slogctx.FromCtx(req.Context()).Error("Failed to get updates.",
				slog.Any("error", err),
			)
			res.WriteHeader(http.StatusNoContent)
			return
		}

		// If updates found, render a notification.
		if updateCount > 0 {
			// // Reset from count.
			// if filters.From != nil {
			// 	filters.From = nil
			// }
			m.HandleUpdatesToast(res, req, "/subscriptions", filters)
		} else {
			res.WriteHeader(http.StatusNoContent)
		}
	}
}

// HandleMarkSubscription handles marking a subscription as read/unread and updates the UI accordingly.
func (m *Manager) HandleMarkSubscription(
	subSvc SubscriptionsService,
	mark models.Mark,
) http.HandlerFunc {
	return func(res http.ResponseWriter, req *http.Request) {
		res.Header().Set(models.ActionHeader, "mark-subscription")

		// Retrieve the subscription details.
		subscription := models.SubscriptionFromCtx(req.Context())
		if subscription == nil {
			m.HandleInternalError(http.StatusNotFound, fmt.Errorf("no subscription in context")).ServeHTTP(res, req)
			return
		}

		// Mark subscription.
		if err := subSvc.MarkSubscriptions(req.Context(), mark, subscription.GetID()); err != nil {
			m.HandleInternalError(
				http.StatusInternalServerError,
				fmt.Errorf("mark subscriptions: %w", err),
			).ServeHTTP(res, req)
			return
		}

		// Update toggle.
		m.NewPartial(templates.SubscriptionMarkToggle(subscription,
			element.WithHXSwapOOB("true"),
		)).Handle().ServeHTTP(res, req)

		// Perform post handling hooks.
		var postMarkHooks = map[string]PostHandlerHook{
			"/subscriptions": postMarkSubscriptionList,
			"/articles":      postMarkSubscriptionArticles(m.SessionMgr),
		}

		prev, found := m.Breadcrumbs.Previous(req.Context())
		if found {
			if hook, ok := postMarkHooks[prev.Path]; ok {
				if err := hook(res, req); err != nil {
					m.HandleInternalError(
						http.StatusInternalServerError,
						fmt.Errorf("run post mark hook: %w", err),
					).ServeHTTP(res, req)
					return
				}
			}
		}

		res.WriteHeader(http.StatusOK)
	}
}

// postMarkSubscriptionList performs post-mark steps when the subscription was marked from the list subscriptions page.
func postMarkSubscriptionList(res http.ResponseWriter, req *http.Request) error {
	subscription := models.SubscriptionFromCtx(req.Context())
	if subscription == nil {
		return fmt.Errorf("no subscription in context")
	}
	filters := ListFiltersFromCtx(req.Context())
	// If we aren't viewing all subscriptions, remove the subscription card.
	if models.View(filters.GetView()) != models.ViewAll {
		res.Header().Set(htmx.HeaderReswap, "delete transition:true swap:300ms")
		res.Header().Set(htmx.HeaderRetarget, htmx.ID(subscription.GetID()).Target())
		res.Header().Set(htmx.HeaderTrigger, "masonry:update")
		res.Header().Set(models.ActionHeader, "mark-subscription")
	}
	return nil
}

// postMarkSubscriptionArticles performs post-mark steps when the subscription was marked from the list articles page.
func postMarkSubscriptionArticles(session SessionManager) PostHandlerHook {
	return func(res http.ResponseWriter, req *http.Request) error {
		subscription := models.SubscriptionFromCtx(req.Context())
		if subscription == nil {
			return fmt.Errorf("no subscription in context")
		}
		htmx.LocationResponse(
			htmx.WithLocationPath("/subscriptions"),
			htmx.WithLocationTarget(layout.ContentID.Target()),
			htmx.WithLocationSwap("innerMorph transition:true"),
			htmx.WithLocationHeaders(map[string]string{
				models.ActionHeader: "mark-subscription",
			}),
		).ServeHTTP(res, req)
		return nil
	}
}

// HandleBulkMarkSubscriptions handles bulk marking subscriptions as read/unread.
func (m *Manager) HandleBulkMarkSubscriptions(svc SubscriptionsService, mark models.Mark) http.HandlerFunc {
	return func(res http.ResponseWriter, req *http.Request) {
		res.Header().Set(models.ActionHeader, "bulk-mark-subscriptions")

		// Decode request parameters.
		request, err := parseForm[*models.BulkSubscriptionsActionRequest](req)
		if err != nil {
			m.HandleInternalError(http.StatusUnprocessableEntity, err).ServeHTTP(res, req)
			return
		}

		switch request.Confirmed {
		case false:
			// Show modal to confirm bulk mark articles.
			m.NewPartial(templates.BulkMarkSubscriptionsModal(mark,
				element.WithHXSwap("none"),
			)).Handle().ServeHTTP(res, req)
		case true:
			// Determine actions to apply based on which route this handler was called from.
			ctx := req.Context()
			switch {
			case strings.Contains(req.Referer(), "/settings"):
				ctx = templx.FragmentKeysToCtx(req.Context(), templates.SubscriptionsTable)
				res.Header().Set(htmx.HeaderRefresh, "true")
			default:
				res.Header().Set(htmx.HeaderRefresh, "true")
			}
			// Mark selected subscriptions.
			if err = svc.MarkSubscriptions(ctx, mark, request.Subscriptions...); err != nil {
				m.HandleInternalError(
					http.StatusInternalServerError,
					fmt.Errorf("mark subscriptions: %w", err),
				).ServeHTTP(res, req.WithContext(ctx))
				return
			}
		}

		res.WriteHeader(http.StatusOK)
	}
}

// HandleFavoriteSubscription handles managing a favorite subscription for a user.
func (m *Manager) HandleFavoriteSubscription(svc SubscriptionsService) http.HandlerFunc {
	return func(res http.ResponseWriter, req *http.Request) {
		res.Header().Set(models.ActionHeader, "favorite-subscription")

		// Retrieve the subscription details.
		subscription := models.SubscriptionFromCtx(req.Context())
		if subscription == nil {
			m.HandleInternalError(http.StatusNotFound, fmt.Errorf("no subscription in context")).ServeHTTP(res, req)
			return
		}

		// Toggle the subscription state.
		subscription.Favorite = !subscription.IsFavorite()
		// Update subscription
		if err := svc.UpdateSubscriptions(req.Context(), subscription); err != nil {
			m.HandleInternalError(
				http.StatusInternalServerError,
				fmt.Errorf("update subscription: %w", err),
			).ServeHTTP(res, req)
			return
		}

		// Update toggle.
		m.NewPartial(templates.SubscriptionFavoriteToggle(subscription,
			element.WithHXSwapOOB("true"),
		)).Handle().ServeHTTP(res, req)
		res.WriteHeader(http.StatusOK)
	}
}

// HandleRemoveSubscription handles removing (unsubscribing) from a subscription.
func (m *Manager) HandleRemoveSubscription(svc SubscriptionsService) http.HandlerFunc {
	return func(res http.ResponseWriter, req *http.Request) {
		res.Header().Set(models.ActionHeader, "remove-subscription")

		// Retrieve the subscription details.
		subscription := models.SubscriptionFromCtx(req.Context())
		if subscription == nil {
			m.HandleInternalError(http.StatusNotFound, fmt.Errorf("no subscription in context")).ServeHTTP(res, req)
			return
		}

		// Decode request parameters.
		request, err := parseForm[*models.ConfirmRequest](req)
		if err != nil {
			m.HandleInternalError(http.StatusUnprocessableEntity, err).ServeHTTP(res, req)
			return
		}

		switch request.Confirmed {
		case false:
			if strings.Contains(req.Referer(), "/subscriptions") {
				// On "/subscriptions", remove the subscription card.
				m.NewPartial(templates.RemoveSubscriptionModal(subscription,
					element.WithHXTarget("#"+subscription.GetID()),
					element.WithHXSwap("delete transition:true"),
				)).Handle().ServeHTTP(res, req)
			} else {
				// On "/articles", don't do anything to the page (a redirect will be triggered).
				m.NewPartial(templates.RemoveSubscriptionModal(subscription,
					element.WithHXSwap("none"),
				)).Handle().ServeHTTP(res, req)
			}
		case true:
			if err := svc.RemoveSubscriptions(req.Context(), subscription.GetID()); err != nil {
				m.HandleInternalError(
					http.StatusInternalServerError,
					fmt.Errorf("remove subscriptions: %w", err),
				).ServeHTTP(res, req)
				return
			}
			switch {
			case strings.Contains(req.Referer(), "/articles"):
				// When the current page is "/articles", redirect the user to "/subscriptions".
				res.Header().Add(htmx.HeaderRedirect, "/subscriptions")
			case strings.Contains(req.Referer(), "/settings"):
				// When on the subscriptions settings page, remove the subscription from the table.
				res.Header().Set(htmx.HeaderReswap, "delete transition:true swap:300ms")
				res.Header().Set(htmx.HeaderRetarget, "#"+subscription.GetID())
			}
			// Show success notification.
			m.HandleNotification(res, req, models.NewSuccessMessage("Unsubscribed from "+subscription.GetTitle(), ""))
		}
	}
}

func (m *Manager) HandleBulkRemoveSubscriptions(svc SubscriptionsService) http.HandlerFunc {
	return func(res http.ResponseWriter, req *http.Request) {
		res.Header().Set(models.ActionHeader, "bulk-remove-subscription")

		// Decode request parameters.
		request, err := parseForm[*models.BulkSubscriptionsActionRequest](req)
		if err != nil {
			m.HandleInternalError(http.StatusUnprocessableEntity, err).ServeHTTP(res, req)
			return
		}

		switch request.Confirmed {
		case false:
			// Show modal to confirm bulk mark articles.
			m.NewPartial(templates.BulkRemoveSubscriptionsModal(element.WithHXSwap("none"))).
				Handle().
				ServeHTTP(res, req)
		case true:
			// Determine actions to apply based on which route this handler was called from.
			ctx := req.Context()
			switch {
			case strings.Contains(req.Referer(), "/settings"):
				ctx = templx.FragmentKeysToCtx(req.Context(), templates.SubscriptionsTable)
				res.Header().Set(htmx.HeaderRefresh, "true")
			default:
				res.Header().Set(htmx.HeaderRefresh, "true")
			}
			// Mark selected subscriptions.
			if err = svc.RemoveSubscriptions(ctx, request.Subscriptions...); err != nil {
				m.HandleInternalError(
					http.StatusInternalServerError,
					fmt.Errorf("bulk remove subscriptions: %w", err),
				).ServeHTTP(res, req.WithContext(ctx))
				return
			}
		}

		res.WriteHeader(http.StatusOK)
	}
}

// EditSubscription contains the data for rendering a page for editing a subscription.
type EditSubscription struct {
	*Page
}

// HandleEditSubscription handles presenting the user with a form for editing a subscription.
func (m *Manager) HandleEditSubscription(subSvc SubscriptionsService) http.HandlerFunc {
	return func(res http.ResponseWriter, req *http.Request) {
		res.Header().Set(models.ActionHeader, "edit-subscription")

		// Retrieve the subscription details.
		subscription := models.SubscriptionFromCtx(req.Context())
		if subscription == nil {
			m.HandleInternalError(http.StatusNotFound, fmt.Errorf("no subscription in context")).ServeHTTP(res, req)
			return
		}

		page := &EditSubscription{
			Page: m.NewPage("/subscriptions/"+subscription.GetID()+"/edit",
				WithSummary("Editing Subscription"),
				WithDescription(subscription.GetTitle()),
			),
		}

		ctx := req.Context()
		switch subscription.GetSubscriptionType() {
		case models.SubscriptionTypeFeed:
			// Convert metadata into edit request data.
			request := &models.FeedSubscriptionRequest{
				SubscriptionID: subscription.GetID(),
				Customisation:  &subscription.Customisation,
				Settings:       &subscription.Settings,
				ArticleFilters: subscription.FeedData.ArticleFilters,
			}
			// Get top suggestedCategories across items in subscription feed and add as suggested suggestedCategories
			// for the subscription.
			request.Customisation.SuggestedCategories = subSvc.GetSubscriptionCategorySuggestions(
				req.Context(),
				[]models.FeedID{subscription.FeedData.GetFeedID()},
				subscription.GetCategories(0),
			)
			// Generate page template.
			page.template = templates.EditFeedSubscription(request, m.Breadcrumbs)
		case models.SubscriptionTypeSearch:
			// Editing SearchSubscription.
			request := &models.SearchSubscriptionRequest{
				Customisation: &subscription.Customisation,
				Settings:      &subscription.Settings,
				Search:        subscription.SearchData.Search,
			}
			// Get suggested categories from existing subscriptions.
			request.Customisation.SuggestedCategories = getCategorySuggestions(ctx).Limit(10).GetCategories()

			request.Search.SubscriptionID = new(subscription.GetID())
			// // Get any extra subscription info for subscription filters.
			// if len(request.Search.Subscriptions) > 0 {
			// 	subscriptions, err := service.GetSubscriptionsByID(ctx, request.Search.Subscriptions...)
			// 	if err != nil {
			// 		m.HandleInternalError(
			// 			http.StatusInternalServerError,
			// 			fmt.Errorf("get subscriptions by ID: %w", err),
			// 		).ServeHTTP(res, req)
			// 		return
			// 	}
			// 	ctx = models.SubscriptionsToCtx(ctx, subscriptions)
			// }
			// Generate page template.
			page.template = templates.EditSearchSubscription(request, m.Breadcrumbs)
		case models.SubscriptionTypeGroup:
			// Get all subscriptions.
			allSubscriptions := models.SubscriptionsFromCtx(req.Context())
			if allSubscriptions == nil {
				m.HandleInternalError(
					http.StatusInternalServerError,
					fmt.Errorf("get user subscriptions: %w", models.ErrCtxValueNotFound),
				).ServeHTTP(res, req)
				return
			}
			// Get the grouped subscriptions.
			groupedSubscriptions := allSubscriptions.FilterByIDs(
				subscription.GroupData.GetGroupedSubscriptionIDs()...)
			if len(groupedSubscriptions) == 0 {
				m.HandleInternalError(
					http.StatusInternalServerError,
					errors.New("no grouped subscriptions!"),
				).ServeHTTP(res, req)
				return
			}
			// Create the request with details from the group subscription.
			request := &models.GroupSubscriptionRequest{
				Customisation:  &subscription.Customisation,
				Settings:       new(subscription.Settings),
				Subscriptions:  make(map[models.SubscriptionID]string),
				SubscriptionID: new(subscription.GetID()),
				ArticleFilters: subscription.GroupData.ArticleFilters,
			}
			// Populate the subscriptions data in the request.
			for subscription := range slices.Values(groupedSubscriptions) {
				request.Subscriptions[subscription.GetID()] = subscription.GetTitle()
			}
			// Get top suggestedCategories across items in subscription feed and add as suggested suggestedCategories
			// for the subscription.
			request.Customisation.SuggestedCategories = subSvc.GetSubscriptionCategorySuggestions(
				req.Context(),
				groupedSubscriptions.GetFeedIDs(),
				groupedSubscriptions.GetCategories(),
			)
			// Generate page template.
			page.template = templates.EditGroupSubscription(request, m.Breadcrumbs)
		case models.SubscriptionTypeEmail:
			request := &models.EditEmailSubscriptionRequest{
				Customisation:  &subscription.Customisation,
				Settings:       new(subscription.Settings),
				SubscriptionID: subscription.GetID(),
			}
			// Get suggested categories from existing subscriptions.
			request.Customisation.SuggestedCategories = getCategorySuggestions(ctx).Limit(10).GetCategories()
			// Create template.
			page.template = templates.EditEmailSubscription(request, m.Breadcrumbs)
		}
		// Render the page.
		page.Handle().ServeHTTP(res, req.WithContext(ctx))
	}
}

func getCategorySuggestions(ctx context.Context, ids ...models.SubscriptionID) models.CategoryCounts {
	allSubscriptions := models.SubscriptionsFromCtx(ctx)
	if allSubscriptions == nil {
		return nil
	}
	subscriptions := allSubscriptions.FilterByIDs(ids...)
	return subscriptions.GetCategoryCounts()
}

// HandleSaveSubscription handles saving the edits made by a user to a subscription.
func (m *Manager) HandleSaveSubscription(cache ImageCache, svc SubscriptionsService) http.HandlerFunc {
	return func(res http.ResponseWriter, req *http.Request) {
		res.Header().Set(models.ActionHeader, "save-subscription")

		// Retrieve the subscription details.
		subscription := models.SubscriptionFromCtx(req.Context())
		if subscription == nil {
			m.HandleInternalError(http.StatusNotFound, fmt.Errorf("no subscription in context")).ServeHTTP(res, req)
			return
		}

		// Generate the appropriate subscription edit request.
		switch models.SubscriptionType(req.FormValue("subscription_type")) {
		case models.SubscriptionTypeFeed:
			request, err := parseMultipartForm[*models.FeedSubscriptionRequest](req)
			if err != nil {
				m.HandleInternalError(http.StatusUnprocessableEntity, err).ServeHTTP(res, req)
				return
			}
			if err := service.EditFeedSubscription(req.Context(), subscription, request); err != nil {
				m.HandleInternalError(http.StatusInternalServerError, err).ServeHTTP(res, req)
				return
			}
		case models.SubscriptionTypeSearch:
			request, err := parseMultipartForm[*models.SearchSubscriptionRequest](req)
			if err != nil {
				m.HandleInternalError(http.StatusUnprocessableEntity, err).ServeHTTP(res, req)
				return
			}
			if err := service.EditSearchSubscription(req.Context(), subscription, request); err != nil {
				m.HandleInternalError(http.StatusInternalServerError, err).ServeHTTP(res, req)
				return
			}
		case models.SubscriptionTypeGroup:
			request, err := parseMultipartForm[*models.GroupSubscriptionRequest](req)
			if err != nil {
				m.HandleInternalError(http.StatusUnprocessableEntity, err).ServeHTTP(res, req)
				return
			}
			if err := service.EditGroupSubscription(req.Context(), subscription, request); err != nil {
				m.HandleInternalError(http.StatusInternalServerError, err).ServeHTTP(res, req)
				return
			}
		case models.SubscriptionTypeEmail:
			request, err := parseMultipartForm[*models.EditEmailSubscriptionRequest](req)
			if err != nil {
				m.HandleInternalError(http.StatusUnprocessableEntity, err).ServeHTTP(res, req)
				return
			}
			if err := service.EditEmailSubscription(req.Context(), subscription, request); err != nil {
				m.HandleInternalError(http.StatusInternalServerError, err).ServeHTTP(res, req)
				return
			}
		}

		// Process any uploaded thumbnail image.
		thumbnail, err := processThumbnail(m.AppConfig, cache, req, subscription.GetID())
		if err != nil {
			m.HandleInternalError(
				http.StatusInternalServerError,
				fmt.Errorf("update subscription: %w", err),
			).ServeHTTP(res, req)
			return
		}
		if thumbnail != "" {
			subscription.Customisation.ImageURL = new(thumbnail)
		}

		// Update the subscription object.
		subscription.UpdatedAt = new(time.Now().UTC())
		if err = svc.UpdateSubscriptions(req.Context(), subscription); err != nil {
			m.HandleInternalError(
				http.StatusInternalServerError,
				fmt.Errorf("update subscription: %w", err),
			).ServeHTTP(res, req)
			return
		}
		m.HandleNotification(res, req,
			models.NewSuccessMessage(
				subscription.GetTitle()+" saved", "",
			),
		)
	}
}

// AddSubscription contains the data for rendering a page for editing a subscription.
type AddSubscription struct {
	*Page
}

// HandleAddSubscription handles showing a form for adding a new subscription.
func (m *Manager) HandleAddSubscription() http.HandlerFunc {
	return func(res http.ResponseWriter, req *http.Request) {
		user := models.UserFromCtx(req.Context())
		if user == nil {
			slogctx.FromCtx(req.Context()).Debug("Get user data failed.",
				slog.Any("error", models.ErrCtxValueNotFound))
			http.Redirect(res, req, "/login", http.StatusSeeOther)
			return
		}
		switch {
		case user.Metadata.SubscriptionLimit != nil && user.Metadata.SubscriptionLimit.Exceeded:
			m.HandleInternalError(http.StatusForbidden, models.ErrSubscriptionLimitExceeded).ServeHTTP(res, req)
			return
		case user.Metadata.NewsletterLimit != nil && user.Metadata.NewsletterLimit.Exceeded:
			m.HandleInternalError(http.StatusForbidden, models.ErrEmailNewsletterLimitExceeded).ServeHTTP(res, req)
			return
		}

		// Get any pre-entered URL (i.e., incoming share links/protocol handlers).
		var (
			givenURL *url.URL
			err      error
		)
		if v := req.FormValue("text"); v != "" && req.FormValue("url") == "" {
			// If URL param is empty and text param is not empty, use text.
			givenURL, err = url.Parse(v)
		}
		if v := req.FormValue("url"); v != "" {
			givenURL, err = models.NormalizeFeedURL(v)
		}
		if err != nil {
			m.HandleInternalError(
				http.StatusUnprocessableEntity,
				err,
				WithUserMessage(
					models.NewWarningMessage("Unable to parse given URL", "Please check your input and try again"),
				),
			).ServeHTTP(res, req)
			return
		}

		request := &models.FeedSubscriptionRequest{
			// Get suggested categories from existing subscriptions.
			Customisation: &models.SubscriptionCustomisation{
				SuggestedCategories: getCategorySuggestions(req.Context()).Limit(10).GetCategories(),
			},
		}
		if givenURL != nil {
			request.URL = givenURL.String()
		}

		// Get any pre-selected suggestion source (i.e., from a previous visit or shared link).
		source := req.FormValue("source")
		switch source {
		case "youtube", "gnews":
		default:
			source = "web"
		}

		page := &AddSubscription{
			Page: m.NewPage("/subscriptions/add",
				WithSummary("Add a Subscription"),
				WithDescription("Create a new subscription to a feed"),
				WithTemplate(templates.AddFeedSubscription(request, source)),
			),
		}

		res.Header().Set(htmx.HeaderPushURL, req.URL.String())
		page.Handle().ServeHTTP(res, req)
	}
}

// HandleAddNewFeedSubscription handles adding a new feed subscription for a user.
func (m *Manager) HandleAddNewFeedSubscription(
	subSvc SubscriptionsService,
	userSvc UserService,
	feedSvc FeedService,
	emailSender EmailSender,
) http.HandlerFunc {
	return m.ValidateSubscriptionLimits(userSvc, subSvc, emailSender)(
		http.HandlerFunc(func(res http.ResponseWriter, req *http.Request) {
			request, err := parseMultipartForm[*models.AddFeedSubscriptionRequest](req)
			if err != nil {
				m.HandleInternalError(http.StatusUnprocessableEntity, err).ServeHTTP(res, req)
				return
			}

			if user := models.UserFromCtx(req.Context()); user == nil {
				slogctx.FromCtx(req.Context()).Debug("Get user data failed.",
					slog.Any("error", models.ErrCtxValueNotFound))
				http.Redirect(res, req, "/login", http.StatusSeeOther)
				return
			}

			slogctx.FromCtx(req.Context()).Debug("Processing add feed subscription.",
				slog.String("feed_url", request.URL),
			)

			// Fetch the feed details from the database.
			feed, err := feedSvc.GetFeed(req.Context(), request.FeedID)
			if err != nil || feed == nil {
				// Fetch the feed details from the URL.
				slogctx.FromCtx(req.Context()).Debug("Fetching new feed details.",
					slog.String("feed_url", request.URL),
				)
				feed, err = feedSvc.FetchFeed(
					req.Context(),
					request.URL,
				)
				if err != nil {
					m.HandleInternalError(
						http.StatusUnprocessableEntity,
						fmt.Errorf("new feed from URL: %w", err),
					).ServeHTTP(res, req)
					return
				}
				// Set the FeedID to ensure consistency.
				if request.FeedID != "" {
					feed.FeedID = request.FeedID
				}
				// Add the feed to the database.
				if err := feedSvc.AddFeed(req.Context(), feed); err != nil {
					m.HandleInternalError(
						http.StatusInternalServerError,
						fmt.Errorf("create feed: %w", err),
					).ServeHTTP(res, req)
					return
				}
				slogctx.Info(req.Context(), "Added new feed.",
					slog.String("feed_url", request.URL),
					slog.String("feed_id", feed.GetID()),
					slog.String("feed_title", feed.GetTitle()),
				)
			} else {
				// For existing feeds, if it is disabled, re-enable it.
				if feed.IsDisabled() {
					feed.SetDisabled(true)
					if err := feedSvc.UpdateFeed(req.Context(), feed); err != nil {
						slogctx.Warn(req.Context(), "Could not re-enable disabled feed.", slog.Any("error", err))
					} else {
						slogctx.Info(req.Context(), "Re-enabled disabled feed.")
					}
				}
			}

			// Create a new subscription.
			subscription, err := service.NewFeedSubscription(req.Context(), feed, nil)
			if err != nil {
				m.HandleInternalError(
					http.StatusInternalServerError,
					fmt.Errorf("create subscription: %w", err),
				).ServeHTTP(res, req)
				return
			}

			// Add subscription to user.
			if err := subSvc.AddSubscriptions(req.Context(), subscription); err != nil {
				m.HandleInternalError(
					http.StatusInternalServerError,
					fmt.Errorf("add subscription: %w", err),
				).ServeHTTP(res, req)
				return
			}
			slogctx.FromCtx(req.Context()).Info("Added user subscription.",
				slog.String("feed_id", subscription.GetFeedID()),
				slog.String("subscription_id", subscription.GetID()),
				slog.String("subscription_title", subscription.GetTitle()),
			)
			// When subscribing from the add-subscription page, deep-link to the new
			// subscription so the user lands somewhere useful rather than back on the
			// suggestions they have just acted on.
			if referer, err := url.Parse(req.Header.Get("HX-Current-URL")); err == nil &&
				strings.HasPrefix(referer.Path, "/subscriptions/add") {
				res.Header().Set("HX-Redirect", "/subscriptions/"+string(subscription.GetID())+"/edit/")
			}
			m.HandleNotification(res, req,
				models.NewSuccessMessage(
					"Subscription Created!",
					subscription.GetTitle(),
				),
			)
		}),
	).ServeHTTP
}

func (m *Manager) HandleSuggestFeeds(feeds FeedService) http.HandlerFunc {
	return func(res http.ResponseWriter, req *http.Request) {
		// Get suggestion text.
		text := validation.SanitizeInput(req.FormValue("suggestion_text"))
		source := validation.SanitizeInput(req.FormValue("suggestion_source"))
		// Ignore empty text string.
		if text == "" {
			res.WriteHeader(http.StatusNoContent)
			return
		}

		switch source {
		case "youtube":
			results, err := feeds.SuggestYoutubeFeeds(req.Context(), text)
			if err != nil {
				slogctx.FromCtx(req.Context()).Warn("Unable generate youtube suggestions.",
					slog.Any("error", err),
				)
				m.NewPartial(templates.ShowSuggestionError(text)).Handle().ServeHTTP(res, req)
				return
			}
			m.NewPartial(templates.ShowFeedSuggestions(results)).Handle().ServeHTTP(res, req)
			return
		case "gnews":
			results, err := feeds.SuggestGoogleNewsFeeds(req.Context(), text)
			if err != nil {
				slogctx.FromCtx(req.Context()).Warn("Unable generate google news suggestions.",
					slog.Any("error", err),
				)
				m.NewPartial(templates.ShowSuggestionError(text)).Handle().ServeHTTP(res, req)
				return
			}
			m.NewPartial(templates.ShowFeedSuggestions(results)).Handle().ServeHTTP(res, req)
			return
		case "web":
			fallthrough
		default:
			results, err := feeds.SuggestFeeds(req.Context(), &models.SuggestFeedsRequest{Text: text, Count: 10})
			if err != nil {
				slogctx.FromCtx(req.Context()).Warn("Unable generate feed suggestions.",
					slog.Any("error", err),
				)
				m.NewPartial(templates.ShowSuggestionError(text)).Handle().ServeHTTP(res, req)
				return
			}
			m.NewPartial(templates.ShowFeedSuggestions(results)).Handle().ServeHTTP(res, req)
			return
		}
	}
}

// HandleAddSearchSubscription handles adding a new search subscription.
func (m *Manager) HandleAddSearchSubscription(
	subSvc SubscriptionsService,
	userSvc UserService,
) http.HandlerFunc {
	return func(res http.ResponseWriter, req *http.Request) {
		user := models.UserFromCtx(req.Context())
		if user == nil {
			slogctx.FromCtx(req.Context()).Debug("Get user data failed.",
				slog.Any("error", models.ErrCtxValueNotFound))
			http.Redirect(res, req, "/login", http.StatusSeeOther)
			return
		}
		switch {
		case user.Metadata.SubscriptionLimit != nil && user.Metadata.SubscriptionLimit.Exceeded:
			m.HandleInternalError(http.StatusForbidden, models.ErrSubscriptionLimitExceeded).ServeHTTP(res, req)
			return
		case user.Metadata.NewsletterLimit != nil && user.Metadata.NewsletterLimit.Exceeded:
			m.HandleInternalError(http.StatusForbidden, models.ErrEmailNewsletterLimitExceeded).ServeHTTP(res, req)
			return
		}

		switch req.Method {
		case http.MethodGet:
			// Get the details.
			request, err := parseForm[*models.SearchRequest](req)
			if err != nil {
				m.HandleInternalError(http.StatusUnprocessableEntity, err).ServeHTTP(res, req)
			}
			if request == nil {
				request = models.NewSearchRequest()
			}
			page := &AddSubscription{
				Page: m.NewPage("/subscriptions/add",
					WithSummary("Add a Subscription"),
					WithDescription("Add a new search subscription"),
					WithTemplate(templates.AddSearchSubscription(
						&models.SearchSubscriptionRequest{
							Search: *request,
							Customisation: &models.SubscriptionCustomisation{
								SuggestedCategories: getCategorySuggestions(req.Context()).Limit(10).GetCategories(),
							},
						},
						m.Breadcrumbs,
					)),
				),
			}
			// Render form.
			page.Handle().ServeHTTP(res, req.WithContext(req.Context()))
		case http.MethodPost:
			request, err := parseMultipartForm[*models.SearchSubscriptionRequest](req)
			if err != nil {
				m.HandleInternalError(http.StatusUnprocessableEntity, err).ServeHTTP(res, req)
			}
			subscription, err := service.NewSearchSubscription(req.Context(), request)
			if err != nil {
				m.HandleInternalError(
					http.StatusInternalServerError,
					fmt.Errorf("create search subscription: %w", err),
				).ServeHTTP(res, req)
			}
			if err := subscription.Validate(); err != nil {
				m.HandleInternalError(
					http.StatusUnprocessableEntity,
					fmt.Errorf("create search subscription: %w", err),
				).ServeHTTP(res, req)
			}
			if err := subSvc.AddSubscriptions(req.Context(), subscription); err != nil {
				m.HandleInternalError(
					http.StatusInternalServerError,
					fmt.Errorf("add search subscription: %w", err),
				).ServeHTTP(res, req)
			}
			m.HandleNotification(res, req, models.NewSuccessMessage("Search Subscription Created!", ""))
		}
	}
}

func (m *Manager) HandleSuggestSubscriptionForSearch(svc SubscriptionsService) http.HandlerFunc {
	return func(res http.ResponseWriter, req *http.Request) {
		request, err := forms.DecodeForm[*models.GetSubscriptionsSuggestionRequest](req)
		if err != nil {
			slogctx.FromCtx(req.Context()).Error("Could not suggest subscriptions.",
				slog.Any("error", err),
			)
			res.WriteHeader(http.StatusNoContent)
			return
		}
		subscriptions, err := svc.GetSubscriptionSuggestions(
			req.Context(),
			request.Text,
			10,
			request.IgnoredSubscriptions,
		)
		if err != nil {
			slogctx.FromCtx(req.Context()).Error("Could not suggest subscriptions.",
				slog.Any("error", err),
			)
			res.WriteHeader(http.StatusNoContent)
			return
		}
		m.NewPartial(partials.SubscriptionSuggestions(subscriptions)).Handle().ServeHTTP(res, req)
	}
}

func (m *Manager) HandleAddSubscriptionToSearch() http.HandlerFunc {
	return func(res http.ResponseWriter, req *http.Request) {
		request, err := forms.DecodeForm[*models.AddSubscriptionToSearchRequest](req)
		if err != nil {
			slogctx.FromCtx(req.Context()).Error("Could not suggest subscriptions.",
				slog.Any("error", err),
			)
			res.WriteHeader(http.StatusNoContent)
			return
		}
		for key, value := range request.SuggestedSubscriptions {
			if value == request.SelectedSubscription {
				m.NewPartial(layout.AddSearchSubscriptionFilter(&models.AddSubscriptionSearchFilterRequest{
					InputName:        "search.subscriptions",
					SubscriptionID:   key,
					SubscriptionName: value,
				})).Handle().ServeHTTP(res, req)
				return
			}
		}
		res.WriteHeader(http.StatusNoContent)
	}
}

// HandleAddGroupSubscription handles adding a new group subscription.
func (m *Manager) HandleAddGroupSubscription(
	subSvc SubscriptionsService,
	userSvc UserService,
) http.HandlerFunc {
	return func(res http.ResponseWriter, req *http.Request) {
		user := models.UserFromCtx(req.Context())
		if user == nil {
			slogctx.FromCtx(req.Context()).Debug("Get user data failed.",
				slog.Any("error", models.ErrCtxValueNotFound))
			http.Redirect(res, req, "/login", http.StatusSeeOther)
			return
		}
		switch {
		case user.Metadata.SubscriptionLimit != nil && user.Metadata.SubscriptionLimit.Exceeded:
			m.HandleInternalError(http.StatusForbidden, models.ErrSubscriptionLimitExceeded).ServeHTTP(res, req)
			return
		case user.Metadata.NewsletterLimit != nil && user.Metadata.NewsletterLimit.Exceeded:
			m.HandleInternalError(http.StatusForbidden, models.ErrEmailNewsletterLimitExceeded).ServeHTTP(res, req)
			return
		}

		switch req.Method {
		case http.MethodGet:
			// Get suggested categories from existing subscriptions.
			suggestedCategories := getCategorySuggestions(req.Context()).Limit(10).GetCategories()

			page := &AddSubscription{
				Page: m.NewPage("/subscriptions/add",
					WithSummary("Add a Subscription"),
					WithDescription("Add a new group subscription"),
					WithTemplate(templates.AddGroupSubscription(
						models.NewGroupSubscriptionRequest(nil, suggestedCategories),
						m.Breadcrumbs,
					)),
				),
			}

			page.Handle().ServeHTTP(res, req)
		case http.MethodPost:
			// Decode request.
			request, err := parseMultipartForm[*models.GroupSubscriptionRequest](req)
			if err != nil {
				m.HandleInternalError(http.StatusUnprocessableEntity, err).ServeHTTP(res, req)
				return
			}

			// Generate subscription metadata from request.
			subscription, err := service.NewGroupSubscription(req.Context(), request)
			if err != nil {
				m.HandleInternalError(
					http.StatusInternalServerError,
					fmt.Errorf("new group subscription: %w", err),
				).ServeHTTP(res, req)
				return
			}
			// Validate subscription.
			if err = subscription.Validate(); err != nil {
				m.HandleInternalError(
					http.StatusUnprocessableEntity,
					fmt.Errorf("validate group subscription: %w", err),
				).ServeHTTP(res, req)
				return
			}
			// Add subscriptions
			if err := subSvc.AddSubscriptions(req.Context(), subscription); err != nil {
				m.HandleInternalError(
					http.StatusInternalServerError,
					fmt.Errorf("add subscriptions: %w", err),
				).ServeHTTP(res, req)
				return
			}
			// Render notification.
			m.HandleNotification(res, req, models.NewSuccessMessage("Group Subscription Created!", ""))
		}
	}
}

func (m *Manager) HandleAddSubscriptionToGroup() http.HandlerFunc {
	return func(res http.ResponseWriter, req *http.Request) {
		// Parse add subscription to group request.
		request, err := parseForm[*models.AddSubscriptionToGroupRequest](req)
		if err != nil {
			m.HandleInternalError(http.StatusUnprocessableEntity, err).ServeHTTP(res, req)
			return
		}
		// Ignore if subscription already added.
		if slices.Contains(slices.Collect(maps.Keys(request.ExistingSubscriptions)), request.SubscriptionID) {
			res.WriteHeader(http.StatusConflict)
			return
		}

		allSubscriptions := models.SubscriptionsFromCtx(req.Context())
		if allSubscriptions == nil {
			m.HandleInternalError(
				http.StatusInternalServerError,
				fmt.Errorf("get user subscriptions: %w", models.ErrCtxValueNotFound),
			).ServeHTTP(res, req)
			return
		}

		subscription := allSubscriptions.GetByID(request.SubscriptionID)
		if subscription == nil {
			m.HandleInternalError(
				http.StatusNotFound,
				fmt.Errorf("add subscription to group: subscription %s not found", request.SubscriptionID),
			).ServeHTTP(res, req)
			return
		}
		m.NewPartial(templates.AddSubscriptionToGroup(
			string(subscription.GetID()),
			subscription.GetTitle(),
		)).Handle().ServeHTTP(res, req)
	}
}

// groupSubscriptionSearchLimit is the maximum number of subscription suggestions returned when searching for
// subscriptions to add to a group subscription.
const groupSubscriptionSearchLimit = 15

// HandleSearchSubscriptionsForGroup handles search requests for subscriptions to add to a group subscription. Only a
// small page of results is returned, so the user's full subscription list is never sent to the client. Subscriptions
// already added to the group are excluded from the results.
func (m *Manager) HandleSearchSubscriptionsForGroup(svc SubscriptionsService) http.HandlerFunc {
	return func(res http.ResponseWriter, req *http.Request) {
		text := validation.SanitizeInput(req.FormValue("suggestion_text"))
		// Collect the IDs of the subscriptions already added to the group, so they aren't suggested again.
		var ignored []models.SubscriptionID
		for key := range req.Form {
			if id, ok := strings.CutPrefix(key, "subscriptions["); ok {
				ignored = append(ignored, models.SubscriptionID(strings.TrimSuffix(id, "]")))
			}
		}
		subscriptions, err := svc.GetSubscriptionSuggestions(req.Context(), text, groupSubscriptionSearchLimit, ignored)
		if err != nil && !errors.Is(err, models.ErrNotFound) {
			slogctx.FromCtx(req.Context()).Error("Unable to search subscriptions.",
				slog.Any("error", err),
			)
			res.WriteHeader(http.StatusInternalServerError)
			return
		}
		// Only feed subscriptions may be added to a group.
		subscriptions = subscriptions.FilterByType(models.SubscriptionTypeFeed)
		if errors.Is(err, models.ErrNotFound) || len(subscriptions) == 0 {
			m.NewPartial(templates.NoSubscriptionSearchResults(text)).Handle().ServeHTTP(res, req)
			return
		}
		m.NewPartial(templates.SubscriptionSearchResults(subscriptions)).Handle().ServeHTTP(res, req)
	}
}

// ExportSubscriptions contains the data for rendering a page for exporting subscriptions.
type ExportSubscriptions struct {
	*Page
}

// HandleExportSubscriptions handles configuring and performing an export of user subscriptions.
func (m *Manager) HandleExportSubscriptions(feedSvc FeedService) http.HandlerFunc {
	page := &ExportSubscriptions{
		Page: m.NewPage("/export",
			WithSummary("Export"),
			WithDescription("Export your subscriptions as OPML"),
			WithTemplate(templates.ExportSubscriptions(m.Breadcrumbs)),
		),
	}
	return func(res http.ResponseWriter, req *http.Request) {
		// Get the user details.
		user := models.UserFromCtx(req.Context())
		if user == nil {
			slogctx.FromCtx(req.Context()).Debug("Get user data failed.",
				slog.Any("error", models.ErrCtxValueNotFound))
			http.Redirect(res, req, "/login", http.StatusSeeOther)
			return
		}
		switch req.Method {
		// GET: show import modal.
		case http.MethodGet:
			page.Handle().ServeHTTP(res, req)
		case http.MethodPost:
			// Get all user subscriptions.
			subscriptions := models.SubscriptionsFromCtx(req.Context())
			if subscriptions == nil {
				m.HandleInternalError(
					http.StatusInternalServerError,
					fmt.Errorf("get user subscriptions: %w", models.ErrCtxValueNotFound),
				).ServeHTTP(res, req)
				return
			}
			// Generate opml file.
			opmlFile, err := feedSvc.GenerateOPML(
				req.Context(),
				subscriptions.FilterByType(models.SubscriptionTypeFeed).GetFeedIDs()...)
			if err != nil {
				m.HandleInternalError(
					http.StatusUnprocessableEntity,
					fmt.Errorf("generate opml: %w", err),
				).ServeHTTP(res, req)
				return
			}

			// Serve the opml content via http.ServeContent.
			res.Header().Set("Content-Type", "text/x-opml+xml; charset=utf-8")
			filename := "Foragd-Export.opml"
			res.Header().Set("Content-Disposition", `attachment; filename="`+filename+`"`)
			http.ServeContent(res, req, filename, time.Now(), bytes.NewReader(opmlFile))
		}
	}
}

// HandleSubscriptionCategories handles adding new categories to a subscription.
func (m *Manager) HandleSubscriptionCategories() http.HandlerFunc {
	// Create a list of standard categories.
	standardCategories := make(models.Categories, 0, len(ollama.IABTier1Categories))
	for category := range slices.Values(ollama.IABTier1Categories) {
		standardCategories = append(standardCategories, category.Label)
	}
	return func(res http.ResponseWriter, req *http.Request) {
		// Get the new category and any existing categories.
		request, err := parseForm[*models.AddCategoryToSubscriptionRequest](req)
		if err != nil {
			m.HandleInternalError(http.StatusUnprocessableEntity, err).ServeHTTP(res, req)
			return
		}

		// Ignore if the new category is an existing one.
		if slices.Contains(slices.Concat(standardCategories, request.ExistingCategories), request.NewCategory) {
			res.WriteHeader(http.StatusNoContent)
			return
		}

		// Add the new category.
		m.NewPartial(templates.AddCategoryToSubscription(request.NewCategory, true)).Handle().ServeHTTP(res, req)
	}
}

func processThumbnail(appCfg AppConfig, cache ImageCache, req *http.Request, objectID string) (string, error) {
	const maxThumbnailSize = 1000000 // Max thumbnail size is 1 MB.

	// Get any uploaded image.
	image, err := forms.DecodeMultipartFile(req, "thumbnail")
	if err != nil && !errors.Is(err, http.ErrMissingFile) {
		return "", fmt.Errorf("parse thumbnail data: %w", err)
	}

	// If the user uploaded a new avatar, process it.
	if image != nil {
		if image.GetSize() > maxThumbnailSize {
			return "", fmt.Errorf("parse thumbnail data: %w", forms.ErrFileTooLarge)
		}
		// Generate a unique ID for the avatar image in the cache using the user ID.
		imageFileID := strconv.FormatUint(xxh3.Hash([]byte(objectID+"thumbnail")), 10)
		// Read the uploaded data and store in the cache.
		imageData, err := io.ReadAll(image)
		if err != nil {
			return "", fmt.Errorf("read thumbnail data: %w", err)
		}
		if err := cache.SaveThumbnail(req.Context(), imageFileID, imageData); err != nil {
			return "", fmt.Errorf("save thumbnail: %w", err)
		}
		// Construct a new full URL to the uploaded avatar on the local server.
		return appCfg.GetBaseURL().JoinPath("/img/subscription/" + imageFileID).String(), nil
	}

	return "", nil
}
