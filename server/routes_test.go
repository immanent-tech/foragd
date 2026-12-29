/*
 * Copyright 2026 Joshua Rich <joshua.rich@gmail.com>.
 * SPDX-License-Identifier: AGPL-3.0-or-later
 */

package server

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/alexedwards/scs/v2"
	"github.com/alexedwards/scs/v2/memstore"
	"github.com/immanent-tech/go-base/config"
	"github.com/immanent-tech/go-base/logging"

	"github.com/immanent-tech/foragd/server/session"
)

// TestNotFoundRouteHasSessionData is a regression test for the "scs: no session data in context" panic.
// Requests that match no route are served by the chi NotFound handler, which renders a Page that reads the
// theme and font style from the session. scs panics when session data is absent from the request context,
// so the NotFound handler must be wrapped in the session middleware.
func TestNotFoundRouteHasSessionData(t *testing.T) {
	// Not parallel: the test sets environment variables that the middleware stack reads at construction time.

	// The Logger middleware reads the log level from the logging package config, which is initialised here.
	logging.New()

	// The CORS middleware validates its configuration and fails every request if it is invalid.
	t.Setenv("CORS_ALLOWEDORIGINS", "http://localhost")

	sessionMgr := scs.New()
	sessionMgr.Store = memstore.New()

	svc := &services{
		// Only the session manager is required to build the router and serve a 404. The remaining services
		// are only dereferenced when their routes are actually handled.
		session: &session.Manager{SessionManager: sessionMgr},
	}
	appCfg := &config.AppConfig{
		AppName:     "foragd-test",
		AppID:       "foragd-test",
		BaseURL:     "http://localhost",
		Environment: config.EnvDevelopment,
	}

	router := buildRouter(svc, appCfg)

	req := httptest.NewRequest(http.MethodGet, "/definitely-not-a-real-page", nil)
	rec := httptest.NewRecorder()
	// This panics with "scs: no session data in context" if the NotFound handler is not wrapped in
	// the session middleware.
	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusNotFound {
		t.Errorf("expected status %d for unknown route, got %d", http.StatusNotFound, rec.Code)
	}
	if body := rec.Body.String(); body == "" {
		t.Error("expected a rendered not-found page, got empty body")
	}
}
