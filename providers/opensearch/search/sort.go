/*
 * Copyright (c) 2026 Immanent Tech
 * SPDX-License-Identifier: AGPL-3.0-or-later
 */

package search

import (
	"encoding/json"
	"slices"

	"github.com/opensearch-project/opensearch-go/v5/opensearchapi"
)

const (
	SortOrderAsc  SortOrder = "asc"
	SortOrderDesc SortOrder = "desc"
)

type SortOrder string

func (o SortOrder) String() string {
	return string(o)
}

type Sorting []map[string]opensearchapi.FieldSort

func NewSortOptions(options ...SortOption) *Sorting {
	sorting := make(Sorting, 0)
	for option := range slices.Values(options) {
		option(&sorting)
	}
	return &sorting
}

func (s Sorting) ToSort() *opensearchapi.Sort {
	sort := opensearchapi.Sort{}
	data, err := json.Marshal(s)
	if err != nil {
		return nil
	}
	sort.SetRaw(data)
	return &sort
}

type SortOption func(*Sorting)

func WithSortField(name string, options ...FieldSortOption) SortOption {
	return func(s *Sorting) {
		sort := opensearchapi.FieldSort{}
		for option := range slices.Values(options) {
			option(&sort)
		}
		*s = append(*s, map[string]opensearchapi.FieldSort{name: sort})
	}
}

type FieldSortOption func(*opensearchapi.FieldSort)

func WithFieldSortOrder(order SortOrder) FieldSortOption {
	return func(s *opensearchapi.FieldSort) {
		o := order.String()
		s.Order = &o
	}
}

func WithFieldSortMissingValue[V validFieldValue](value V) FieldSortOption {
	return func(s *opensearchapi.FieldSort) {
		v := newFieldValue(value)
		s.Missing = v
	}
}
