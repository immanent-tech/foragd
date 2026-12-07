// Copyright 2026 Joshua Rich <joshua.rich@gmail.com>.
// SPDX-License-Identifier: 	AGPL-3.0-or-later

package gerror

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"sync"

	"cloud.google.com/go/errorreporting"

	"github.com/immanent-tech/go-base/config"

	gcp "github.com/immanent-tech/foragd/providers/google"
)

var (
	clientMu    sync.Mutex
	errorClient *errorreporting.Client
)

// Init creates the error reporting client. Call it once at startup; it is safe to call again after a failure.
func Init(ctx context.Context) error {
	_, err := getClient(ctx)
	return err
}

func getClient(ctx context.Context) (*errorreporting.Client, error) {
	clientMu.Lock()
	defer clientMu.Unlock()

	if errorClient != nil {
		return errorClient, nil
	}

	cfg, err := gcp.LoadConfig()
	if err != nil {
		return nil, fmt.Errorf("load config: %w", err)
	}
	appCfg, err := config.LoadAppConfig()
	if err != nil {
		return nil, fmt.Errorf("load app config: %w", err)
	}

	c, err := errorreporting.NewClient(ctx, cfg.ProjectID, errorreporting.Config{
		ServiceName:    cfg.Service,
		ServiceVersion: appCfg.Version,
		OnError: func(err error) {
			slog.ErrorContext(ctx, "Could not report error to cloud console", slog.Any("error", err))
		},
	})
	if err != nil {
		return nil, fmt.Errorf("create error reporting client: %w", err)
	}

	errorClient = c
	slog.InfoContext(ctx, "GCP error client created.")
	return c, nil
}

// Close flushes buffered reports and releases the client. Call it during graceful shutdown.
func Close() error {
	clientMu.Lock()
	defer clientMu.Unlock()
	if errorClient == nil {
		return nil
	}
	err := errorClient.Close() // Close flushes first
	errorClient = nil
	return err
}

// ReportError reports an error to the Cloud Console. The error client auto populates the error context of the error.
// For more details about the context see: https://cloud.google.com/error-reporting/reference/rest/v1beta1/ErrorContext.
func ReportError(rawErr error) {
	c, err := getClient(context.Background())
	if err != nil {
		slog.Warn("Unable to report error to google cloud console.",
			slog.Any("error", err))
		return
	}
	c.Report(errorreporting.Entry{
		Error: rawErr,
	})
}

// ReportPanic reports a recovered panic to the Cloud Error Reporting console, attaching the request context and the
// stack of the panicking goroutine.
func ReportPanic(err error, req *http.Request, stack []byte) {
	c, err := getClient(context.Background())
	if err != nil {
		slog.Warn("Unable to report error to google cloud console.",
			slog.Any("error", err))
		return
	}
	c.Report(errorreporting.Entry{
		Error: err,
		Req:   req,
		Stack: stack,
	})
}
