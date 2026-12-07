// Copyright 2026 Joshua Rich <joshua.rich@gmail.com>.
// SPDX-License-Identifier: 	AGPL-3.0-or-later

package middlewares

import (
	"errors"
	"fmt"
	"net/http"
	"runtime/debug"
	"strings"

	"github.com/go-chi/chi/v5/middleware"

	gerror "github.com/immanent-tech/foragd/providers/google/error"
)

// Recoverer is a modified version of the standard chi Recoverer middleware that additional logs to the GCP error
// console.
func Recoverer(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ww := middleware.NewWrapResponseWriter(w, r.ProtoMajor)

		defer func() {
			rvr := recover()
			if rvr == nil {
				return
			}

			if err, ok := rvr.(error); ok && errors.Is(err, http.ErrAbortHandler) {
				panic(rvr) // let net/http abort the connection
			}

			stack := debug.Stack()

			err, ok := rvr.(error)
			if !ok {
				err = fmt.Errorf("panic: %v", rvr)
			}

			safely(func() { gerror.ReportPanic(err, r, stack) }) // ideally: ReportError(err, r, stack)

			if logEntry := middleware.GetLogEntry(r); logEntry != nil {
				logEntry.Panic(rvr, stack)
			} else {
				middleware.PrintPrettyStack(rvr)
			}

			if !isUpgrade(r) && ww.Status() == 0 {
				ww.WriteHeader(http.StatusInternalServerError)
			}
		}()

		next.ServeHTTP(ww, r)
	})
}

func safely(f func()) {
	defer func() { _ = recover() }()
	f()
}

func isUpgrade(r *http.Request) bool {
	for v := range strings.SplitSeq(r.Header.Get("Connection"), ",") {
		if strings.EqualFold(strings.TrimSpace(v), "upgrade") {
			return true
		}
	}
	return false
}
