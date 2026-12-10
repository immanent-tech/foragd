/*
 * Copyright (c) 2026 Immanent Tech
 * SPDX-License-Identifier: AGPL-3.0-or-later
 */

package layout

import (
	"context"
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
