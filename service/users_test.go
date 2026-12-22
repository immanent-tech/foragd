/*
 * Copyright (c) 2026 Immanent Tech
 * SPDX-License-Identifier: AGPL-3.0-or-later
 */

package service

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/immanent-tech/foragd/models"
)

func newTestUserService(t *testing.T) (*UserService, *fakeOpenSearch) {
	t.Helper()

	fake := newFakeOpenSearch()
	osc := newFakeOpenSearchClient(t, fake)

	usersSvc, err := LoadUsersService(context.Background(), osc)
	require.NoError(t, err, "load users service")
	t.Cleanup(func() { _ = usersSvc.Close() })

	return usersSvc, fake
}

// buildTestUser constructs a models.User with all required fields populated so
// seeded docs look like real accounts.
func buildTestUser(id models.UserID, mutate ...func(*models.User)) *models.User {
	user := &models.User{
		UserID:         id,
		CreatedAt:      time.Now().UTC(),
		Email:          string(id) + "@example.com",
		ExternalUserID: "ext_" + id,
		Nickname:       "User " + id,
		Provider:       "local",
	}
	for _, fn := range mutate {
		fn(user)
	}
	return user
}

// seedTestUser stores a models.User under the users index and returns it.
func seedTestUser(t *testing.T, fake *fakeOpenSearch, id models.UserID, mutate ...func(*models.User)) *models.User {
	t.Helper()

	user := buildTestUser(id, mutate...)
	fake.seed(t, "users", string(id), user)
	return user
}

// seedUserSubscription populates the user's subscription union with the given raw
// JSON. The union's backing field is unexported, so it can only be set through
// UnmarshalJSON.
func seedUserSubscription(t *testing.T, user *models.User, raw string) {
	t.Helper()

	var sub models.User_Subscription
	require.NoError(t, json.Unmarshal([]byte(raw), &sub), "unmarshal subscription union")
	user.Subscription = &sub
}

func countSearchRequests(fake *fakeOpenSearch) int {
	count := 0
	for _, p := range fake.requestPaths() {
		if strings.Contains(p, "/_search") {
			count++
		}
	}
	return count
}

func TestLoadUsersService_NilClient(t *testing.T) {
	usersSvc, err := LoadUsersService(context.Background(), nil)
	require.Error(t, err)
	assert.Nil(t, usersSvc)
}

func TestUserService_GetUser(t *testing.T) {
	usersSvc, fake := newTestUserService(t)
	ctx := context.Background()

	seedTestUser(t, fake, "user_1")

	t.Run("found", func(t *testing.T) {
		user, err := usersSvc.GetUser(ctx, "user_1")
		require.NoError(t, err)
		require.NotNil(t, user)
		assert.Equal(t, models.UserID("user_1"), user.GetID())
		assert.Equal(t, "ext_user_1", user.GetExternalID())
	})

	t.Run("missing returns ErrNotFound", func(t *testing.T) {
		user, err := usersSvc.GetUser(ctx, "user_missing")
		require.ErrorIs(t, err, models.ErrNotFound)
		assert.Nil(t, user)
	})
}

func TestUserService_GetAllUsers(t *testing.T) {
	usersSvc, fake := newTestUserService(t)
	ctx := context.Background()

	seedTestUser(t, fake, "user_1")
	seedTestUser(t, fake, "user_2")

	users, err := usersSvc.GetAllUsers(ctx)
	require.NoError(t, err)
	require.Len(t, users, 2)

	ids := make([]models.UserID, 0, len(users))
	for _, u := range users {
		ids = append(ids, u.GetID())
	}
	assert.ElementsMatch(t, []models.UserID{"user_1", "user_2"}, ids)
}

func TestUserService_GetUserByExternalID(t *testing.T) {
	usersSvc, fake := newTestUserService(t)
	ctx := context.Background()

	seedTestUser(t, fake, "user_1")

	t.Run("found and cached", func(t *testing.T) {
		user, err := usersSvc.GetUserByExternalID(ctx, "ext_user_1")
		require.NoError(t, err)
		require.NotNil(t, user)
		assert.Equal(t, models.UserID("user_1"), user.GetID())

		assert.Equal(t, 1, countSearchRequests(fake), "the first lookup should hit OpenSearch once")

		cached, err := usersSvc.GetUserByExternalID(ctx, "ext_user_1")
		require.NoError(t, err)
		assert.Equal(t, models.UserID("user_1"), cached.GetID())
		assert.Equal(t, 1, countSearchRequests(fake), "the second lookup should be served from cache")
	})

	t.Run("missing external ID returns ErrNotFound", func(t *testing.T) {
		user, err := usersSvc.GetUserByExternalID(ctx, "ext_missing")
		require.ErrorIs(t, err, models.ErrNotFound)
		assert.Nil(t, user)
	})
}

func TestUserService_GetUserByEmail(t *testing.T) {
	usersSvc, fake := newTestUserService(t)
	ctx := context.Background()

	seedTestUser(t, fake, "user_1") // email: user_1@example.com

	t.Run("found", func(t *testing.T) {
		user, err := usersSvc.GetUserByEmail(ctx, "user_1@example.com")
		require.NoError(t, err)
		require.NotNil(t, user)
		assert.Equal(t, models.UserID("user_1"), user.GetID())
	})

	t.Run("missing returns ErrNotFound", func(t *testing.T) {
		user, err := usersSvc.GetUserByEmail(ctx, "nobody@example.com")
		require.ErrorIs(t, err, models.ErrNotFound)
		assert.Nil(t, user)
		// The zero-hit branch used to format a nil error with %w, leaving a
		// "%!w(<nil>)" artifact in the message.
		assert.NotContains(t, err.Error(), "%!w")
	})
}

func TestUserService_GetUserBySubscriptionEmail(t *testing.T) {
	usersSvc, fake := newTestUserService(t)
	ctx := context.Background()

	seedTestUser(t, fake, "user_1", func(u *models.User) {
		u.Settings.SubscriptionEmail = strPtr("news@example.com")
	})

	t.Run("found", func(t *testing.T) {
		user, err := usersSvc.GetUserBySubscriptionEmail(ctx, "news@example.com")
		require.NoError(t, err)
		require.NotNil(t, user)
		assert.Equal(t, models.UserID("user_1"), user.GetID())
	})

	t.Run("matches any of several emails", func(t *testing.T) {
		user, err := usersSvc.GetUserBySubscriptionEmail(ctx, "other@example.com", "news@example.com")
		require.NoError(t, err)
		require.NotNil(t, user)
		assert.Equal(t, models.UserID("user_1"), user.GetID())
	})

	t.Run("missing returns ErrNotFound", func(t *testing.T) {
		user, err := usersSvc.GetUserBySubscriptionEmail(ctx, "nobody@example.com")
		require.ErrorIs(t, err, models.ErrNotFound)
		assert.Nil(t, user)
	})
}

func TestUserService_GetUserBySubscriptionFields(t *testing.T) {
	tests := []struct {
		name    string
		subJSON string
		value   string
		lookup  func(*UserService, context.Context, string) (*models.User, error)
	}{
		{
			name:    "subscription ID",
			subJSON: `{"subscription_id": "sub_123"}`,
			value:   "sub_123",
			lookup: func(s *UserService, ctx context.Context, v string) (*models.User, error) {
				return s.GetUserBySubscriptionID(ctx, v)
			},
		},
		{
			name:    "purchase token",
			subJSON: `{"purchase_token": "tok_abc"}`,
			value:   "tok_abc",
			lookup: func(s *UserService, ctx context.Context, v string) (*models.User, error) {
				return s.GetUserByPurchaseToken(ctx, v)
			},
		},
		{
			name:    "customer ID",
			subJSON: `{"customer_id": "cus_xyz"}`,
			value:   "cus_xyz",
			lookup: func(s *UserService, ctx context.Context, v string) (*models.User, error) {
				return s.GetUserByCustomerID(ctx, v)
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			usersSvc, fake := newTestUserService(t)
			ctx := context.Background()

			user := buildTestUser("user_1", func(u *models.User) {
				seedUserSubscription(t, u, tt.subJSON)
			})
			fake.seed(t, "users", "user_1", user)

			got, err := tt.lookup(usersSvc, ctx, tt.value)
			require.NoError(t, err, "lookup by %s", tt.name)
			require.NotNil(t, got)
			assert.Equal(t, models.UserID("user_1"), got.GetID())

			_, err = tt.lookup(usersSvc, ctx, "no_such_value")
			require.ErrorIs(t, err, models.ErrNotFound, "unknown %s should not match", tt.name)
		})
	}
}

func TestUserService_UpdateUser(t *testing.T) {
	usersSvc, fake := newTestUserService(t)
	ctx := context.Background()

	stored := seedTestUser(t, fake, "user_1")

	require.NoError(t, usersSvc.UpdateUser(ctx, stored, map[string]any{
		"nickname": "New Nickname",
	}))

	t.Run("partial update was merged into the stored doc", func(t *testing.T) {
		raw, ok := fake.getDoc("users", "user_1")
		require.True(t, ok, "user doc should still exist")

		var updated map[string]any
		require.NoError(t, json.Unmarshal(raw, &updated))
		assert.Equal(t, "New Nickname", updated["nickname"])
		assert.NotEmpty(t, updated["updated_at"], "UpdateUser should stamp updated_at")
		assert.Equal(t, "ext_user_1", updated["external_user_id"], "untouched fields should survive")
	})

	t.Run("used the update API", func(t *testing.T) {
		assert.Contains(t, fake.requestPaths(), http.MethodPost+" /users__rw/_update/user_1")
	})
}

func TestUserService_AddUser(t *testing.T) {
	usersSvc, fake := newTestUserService(t)
	ctx := context.Background()

	user := buildTestUser("user_new")
	require.NoError(t, usersSvc.AddUser(ctx, user))

	t.Run("document was created", func(t *testing.T) {
		raw, ok := fake.getDoc("users", "user_new")
		require.True(t, ok)

		var stored map[string]any
		require.NoError(t, json.Unmarshal(raw, &stored))
		assert.Equal(t, "user_new", stored["user_id"])
		assert.Equal(t, "ext_user_new", stored["external_user_id"])
	})

	t.Run("user is retrievable", func(t *testing.T) {
		got, err := usersSvc.GetUser(ctx, "user_new")
		require.NoError(t, err)
		require.NotNil(t, got)
		assert.Equal(t, models.UserID("user_new"), got.GetID())
	})

	t.Run("used the create API", func(t *testing.T) {
		assert.Contains(t, fake.requestPaths(), http.MethodPut+" /users__rw/_create/user_new")
	})
}

func TestUserService_DeleteUser(t *testing.T) {
	usersSvc, fake := newTestUserService(t)
	ctx := context.Background()

	user := seedTestUser(t, fake, "user_1")
	seedTestUser(t, fake, "user_2")

	// One subscription and one scheduled job per user.
	fake.seed(t, "subscriptions", "sub_1", map[string]any{"subscription_id": "sub_1", "user_id": "user_1"})
	fake.seed(t, "subscriptions", "sub_2", map[string]any{"subscription_id": "sub_2", "user_id": "user_2"})
	fake.seed(t, "scheduler", "job_1", map[string]any{"job_id": "job_1", "job_data": map[string]any{"user_id": "user_1"}})
	fake.seed(t, "scheduler", "job_2", map[string]any{"job_id": "job_2", "job_data": map[string]any{"user_id": "user_2"}})

	require.NoError(t, usersSvc.DeleteUser(ctx, user))

	t.Run("user document was deleted", func(t *testing.T) {
		_, ok := fake.getDoc("users", "user_1")
		assert.False(t, ok)

		_, ok = fake.getDoc("users", "user_2")
		assert.True(t, ok, "other users must be untouched")
	})

	t.Run("the user's subscriptions were deleted", func(t *testing.T) {
		_, ok := fake.getDoc("subscriptions", "sub_1")
		assert.False(t, ok)

		_, ok = fake.getDoc("subscriptions", "sub_2")
		assert.True(t, ok, "other users' subscriptions must be untouched")
	})

	t.Run("the user's scheduled jobs were deleted", func(t *testing.T) {
		_, ok := fake.getDoc("scheduler", "job_1")
		assert.False(t, ok)

		_, ok = fake.getDoc("scheduler", "job_2")
		assert.True(t, ok, "other users' jobs must be untouched")
	})

	t.Run("used delete and scoped delete_by_query calls", func(t *testing.T) {
		paths := fake.requestPaths()
		assert.Contains(t, paths, http.MethodDelete+" /users__rw/_doc/user_1")
		assert.Contains(t, paths, http.MethodPost+" /subscriptions__rw/_delete_by_query")
		assert.Contains(t, paths, http.MethodPost+" /scheduler__rw/_delete_by_query")
	})
}