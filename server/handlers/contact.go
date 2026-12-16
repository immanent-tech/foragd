// Copyright 2026 Joshua Rich <joshua.rich@gmail.com>.
// SPDX-License-Identifier: 	AGPL-3.0-or-later

package handlers

import (
	"fmt"
	"net/http"
	"strings"

	slogctx "github.com/veqryn/slog-context"

	"github.com/immanent-tech/foragd/models"
	"github.com/immanent-tech/foragd/providers/resend"
	"github.com/immanent-tech/foragd/web/templates"
)

type Contact struct {
	*Page
}

func (m *Manager) HandleContact() http.HandlerFunc {
	page := &Contact{
		Page: m.NewPage("/contact",
			WithSummary("Contact Us"),
			WithDescription("Get in touch with the developers of Foragd."),
			WithMetadataDescription("Get in touch with the developers of Foragd."),
			WithTemplate(templates.Contact()),
		),
	}
	return page.Handle()
}

func (m *Manager) HandleSubmitContact(emailSender EmailSender) http.HandlerFunc {
	return func(res http.ResponseWriter, req *http.Request) {
		if emailSender == nil {
			slogctx.Warn(req.Context(), "Ignoring submit contact. No email service configured.")
			return
		}

		// Validate the subscription issue request.
		request, err := parseMultipartForm[*models.ContactRequest](req)
		if err != nil {
			m.HandleInternalError(http.StatusUnprocessableEntity, err).ServeHTTP(res, req)
			return
		}

		// Build issue body.
		var bodyBuilder strings.Builder
		bodyBuilder.WriteString("Contact Email: ")
		bodyBuilder.WriteString(request.ContactEmail)
		bodyBuilder.WriteRune('\n')
		bodyBuilder.WriteString("Details:")
		bodyBuilder.WriteRune('\n')
		bodyBuilder.WriteString(request.Details)
		bodyBuilder.WriteRune('\n')

		if err := emailSender.Send(req.Context(),
			resend.WithFrom[*resend.Email]("no-reply@foragd.app"),
			resend.WithReplyTo[*resend.Email](request.ContactEmail),
			resend.WithTo("support@immanent.tech"),
			resend.WithSubject[*resend.Email]("Contact form submission from "+request.ContactEmail),
			resend.WithTextContent(bodyBuilder.String()),
			resend.WithTag(resend.TagCategory, resend.TagCategorySupport),
		); err != nil {
			m.HandleExternalError(&models.APIError{
				InternalError: fmt.Errorf("send contact email: %w", err),
				StatusCode:    http.StatusInternalServerError,
				UserMessage: models.NewErrorMessage(
					"Unable to submit form",
					"There was a problem with the request. Please try again.",
				),
			}).ServeHTTP(res, req)
			return
		}

		// Show notification of issue reported.
		m.HandleNotification(res, req,
			models.NewInfoMessage(
				"Thanks for contacting us!",
				"If we need to reach out to discuss, we will send you an email to the address that was submitted.",
			),
		)
	}
}
