// Copyright 2026 Joshua Rich <joshua.rich@gmail.com>.
// SPDX-License-Identifier: 	AGPL-3.0-or-later

package opensearch

import (
	"errors"
	"fmt"
	"net/http"

	"github.com/opensearch-project/opensearch-go/v5"

	"github.com/immanent-tech/foragd/models"
)

var (
	// ErrExtractSource is returned when an error occurred extracting the source of a document from the response hits.
	ErrExtractSource      = errors.New("could not extract document _source")
	ErrExtractAggregation = errors.New("could not extract aggregation")
	ErrAggregationEmpty   = errors.New("aggregation is empty")
)

func HandleError(msg string, err error) *models.APIError {
	if osErr, ok := errors.AsType[*opensearch.StructError](err); ok {
		return models.NewAPIError(osErr.Status, fmt.Errorf("%s: %w", msg, err))
	}
	return models.NewAPIError(http.StatusInternalServerError, fmt.Errorf("%s: %w", msg, err))
}
