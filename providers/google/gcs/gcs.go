// Copyright 2025 Joshua Rich <joshua.rich@gmail.com>.
// SPDX-License-Identifier: 	AGPL-3.0-or-later

// Code originally from https://github.com/willnorris/imageproxy/blob/main/internal/gcscache/gcscache.go

package gcs

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"path"
	"sync"

	"cloud.google.com/go/storage"
	"github.com/maypok86/otter/v2"
	slogctx "github.com/veqryn/slog-context"

	"github.com/immanent-tech/foragd/models"
	gcp "github.com/immanent-tech/foragd/providers/google"
)

type Bucket struct {
	storage *storage.BucketHandle
	cache   *otter.Cache[string, []byte]

	prefix string
}

// bucketCache is an in-memory cache for gcs bucket objects. Size-based eviction.
var bucketCache = sync.OnceValue(func() *otter.Cache[string, []byte] {
	return otter.Must(&otter.Options[string, []byte]{
		MaximumWeight: 256 * 1024 * 1024, // 256MB
		Weigher: func(key string, value []byte) uint32 {
			return uint32(len(key) + len(value))
		},
	})
})

func (b *Bucket) load(ctx context.Context, key string) ([]byte, error) {
	r, err := b.object(key).NewReader(ctx)
	switch {
	case err != nil && errors.Is(err, storage.ErrObjectNotExist):
		return nil, fmt.Errorf("load %s: %w", key, errors.Join(err, otter.ErrNotFound))
	case err != nil && !errors.Is(err, storage.ErrObjectNotExist):
		return nil, fmt.Errorf("load %s: %w", key, err)
	}
	defer r.Close()
	value, err := io.ReadAll(r)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", key, err)
	}
	return value, nil
}

// Get fetches the object with the given key from the bucket.
func (b *Bucket) Get(ctx context.Context, key string) ([]byte, bool) {
	obj, err := b.cache.Get(ctx, key, otter.LoaderFunc[string, []byte](b.load))
	if err != nil {
		slogctx.Error(ctx, "Could not read from cache", slog.String("key", key), slog.Any("error", err))
		return nil, false
	}
	return obj, true
}

// Copy will copy the object data with the given key to the given [io.Writer].
func (b *Bucket) Copy(ctx context.Context, key string, buf io.Writer) error {
	obj, err := b.cache.Get(ctx, key, otter.LoaderFunc[string, []byte](b.load))
	if err != nil {
		if errors.Is(err, storage.ErrObjectNotExist) {
			return models.NewAPIError(http.StatusNotFound, err)
		}
		return gcp.APIError("copy object", err) //nolint:wrapcheck // unnecessary.
	}

	if _, err = io.Copy(buf, bytes.NewReader(obj)); err != nil {
		return gcp.APIError("copy object", err) //nolint:wrapcheck // unnecessary.
	}

	return nil
}

// Set creates or updates the object data in the bucket with the given key.
func (b *Bucket) Set(ctx context.Context, key string, value []byte) {
	objWriter := b.object(key).NewWriter(ctx)
	if _, err := objWriter.Write(value); err != nil {
		slogctx.FromCtx(ctx).Warn("Could not write object to bucket.",
			slog.String("bucket", b.storage.BucketName()),
			slog.Any("error", err),
		)
	}
	if err := objWriter.Close(); err != nil {
		slogctx.FromCtx(ctx).Warn("Could not close object writer.",
			slog.String("bucket", b.storage.BucketName()),
			slog.Any("error", err),
		)
	}
	b.cache.Set(key, value)
}

// Delete removes the object data with the given key.
func (b *Bucket) Delete(ctx context.Context, key string) {
	if err := b.object(key).Delete(ctx); err != nil {
		slogctx.FromCtx(ctx).Warn("Could not delete object.",
			slog.String("bucket", b.storage.BucketName()),
			slog.Any("error", err),
		)
	}
	b.cache.Invalidate(key)
}

func (b *Bucket) object(key string) *storage.ObjectHandle {
	name := path.Join(b.prefix, key)
	return b.storage.Object(name)
}

func Connect(ctx context.Context, name, prefix string) (*Bucket, error) {
	client, err := storage.NewClient(ctx)
	if err != nil {
		return nil, gcp.APIError("create storage client", err) //nolint:wrapcheck // unnecessary.
	}

	slogctx.FromCtx(ctx).Info("Connect to GCS bucket.",
		slog.String("bucket", name),
	)

	return &Bucket{
		prefix:  prefix,
		storage: client.Bucket(name),
		cache:   bucketCache(),
	}, nil
}
