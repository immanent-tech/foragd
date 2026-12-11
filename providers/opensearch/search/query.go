// Copyright 2026 Joshua Rich <joshua.rich@gmail.com>.
// SPDX-License-Identifier: 	AGPL-3.0-or-later

package search

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/opensearch-project/opensearch-go/v5/opensearchapi"
)

const (
	OperatorAnd Operator = "and"
	OperatorOr  Operator = "or"
)

type Operator string

func (o Operator) String() string {
	return string(o)
}

// QueryOption is a functional option to configure a query for a search request.
type QueryOption func(*opensearchapi.CommonQueryDSLQueryContainer)

// MatchAllQuery matches all documents.
//
// https://docs.opensearch.org/latest/query-dsl/match-all/
func MatchAllQuery() QueryOption {
	return func(q *opensearchapi.CommonQueryDSLQueryContainer) {
		q.MatchAll = &opensearchapi.CommonQueryDSLQueryBase{}
	}
}

// TermQuery matches documents with a field with the given value.
//
// https://docs.opensearch.org/latest/query-dsl/term/term/
func TermQuery[V any](field string, query V, options ...CommonQueryOption) QueryOption {
	return func(q *opensearchapi.CommonQueryDSLQueryContainer) {
		if q.Term == nil {
			q.Term = make(map[string]opensearchapi.CommonQueryDSLTermQuery)
		}
		fieldValue := newFieldValue(query)
		if fieldValue == nil {
			return
		}
		base := opensearchapi.CommonQueryDSLQueryBase{}
		for option := range slices.Values(options) {
			option(&base)
		}
		value := opensearchapi.CommonQueryDSLTermQueryValue{
			CommonQueryDSLQueryBase: base,
			Value:                   fieldValue,
		}
		q.Term[field] = opensearchapi.NewCommonQueryDSLTermQueryFromValue(value)
	}
}

// TermsQuery matches documents with a field with the given value.
// NOTE: using a bool until its clearer how to constuct a terms query with the typed API.
//
// https://docs.opensearch.org/latest/query-dsl/term/terms/
func TermsQuery[V any](field string, values []V, options ...CommonQueryOption) QueryOption {
	return func(q *opensearchapi.CommonQueryDSLQueryContainer) {
		if len(values) == 0 {
			return
		}
		fieldValues := make([]opensearchapi.FieldValue, 0, len(values))
		for value := range slices.Values(values) {
			if fv := newFieldValue(value); fv != nil {
				fieldValues = append(fieldValues, *fv)
			}
		}
		if len(fieldValues) == 0 {
			return
		}
		q.Terms = &opensearchapi.CommonQueryDSLTermsQuery{
			Fields: map[string]opensearchapi.CommonQueryDSLTermsQueryField{
				field: opensearchapi.NewCommonQueryDSLTermsQueryFieldFromArray(fieldValues),
			},
		}
	}
}

func TermsQueryFromQuery(field, index, path string, query QueryOption) QueryOption {
	return func(q *opensearchapi.CommonQueryDSLQueryContainer) {
		type termsQueryDefintion struct {
			Index string          `json:"index"`
			Path  string          `json:"path"`
			Query json.RawMessage `json:"query"`
		}
		termsQuery := termsQueryDefintion{
			Index: index,
			Path:  path,
		}
		clause := &opensearchapi.CommonQueryDSLQueryContainer{}
		query(clause)
		data, err := json.Marshal(clause)
		if err != nil {
			return
		}
		termsQuery.Query = data

		data, err = json.Marshal(termsQuery)
		if err != nil {
			return
		}

		terms := opensearchapi.CommonQueryDSLTermsQueryField{}
		terms.SetRaw(data)

		q.Terms = &opensearchapi.CommonQueryDSLTermsQuery{
			Fields: map[string]opensearchapi.CommonQueryDSLTermsQueryField{
				field: terms,
			},
		}
	}
}

// TermsQueryOption is a functional option applied to a [TermsQuery].
type TermsQueryOption func(*opensearchapi.CommonQueryDSLTermsQuery)

// MatchQuery performs full-text matching on a field with a value.
//
// https://docs.opensearch.org/latest/query-dsl/full-text/match/
func MatchQuery[V any](field string, query V, options ...CommonQueryOption) QueryOption {
	return func(q *opensearchapi.CommonQueryDSLQueryContainer) {
		fieldValue := newFieldValue(query)
		if fieldValue == nil {
			return
		}
		if q.Match == nil {
			q.Match = make(map[string]opensearchapi.CommonQueryDSLMatchQuery)
		}
		value := opensearchapi.CommonQueryDSLMatchQueryQuery{
			Query: fieldValue,
		}
		for option := range slices.Values(options) {
			option(&value.CommonQueryDSLQueryBase)
		}
		q.Match[field] = opensearchapi.NewCommonQueryDSLMatchQueryFromQuery(value)
	}
}

// newFieldValue turns a regular type into the appropriate [opensearchapi.FieldValue]. Used by [TermQuery],
// [TermsQuery], [MatchQuery].
func newFieldValue(value any) *opensearchapi.FieldValue {
	switch v := value.(type) {
	case bool:
		return new(opensearchapi.NewFieldValueFromBool(v))
	case float64:
		return new(opensearchapi.NewFieldValueFromFloat64(v))
	case string:
		// Ignore empty string values.
		if v == "" {
			return nil
		}
		return new(opensearchapi.NewFieldValueFromString(v))
	case fmt.Stringer:
		// Ignore empty string values.
		if v.String() == "" {
			return nil
		}
		return new(opensearchapi.NewFieldValueFromString(v.String()))
	default:
		slog.Warn("Could not determine field value type", slog.String("type", fmt.Sprintf("%T", value)))
		return nil
	}
}

// MultiMatchQuery runs a match query against multiple fields at once.
//
// https://docs.opensearch.org/latest/query-dsl/full-text/multi-match/
func MultiMatchQuery(query string, fields []string, options ...MultiMatchOption) QueryOption {
	return func(q *opensearchapi.CommonQueryDSLQueryContainer) {
		// Ignore empty strings.
		if query == "" {
			return
		}
		mm := &opensearchapi.CommonQueryDSLMultiMatchQuery{
			Query:  query,
			Fields: new(strings.Join(fields, ",")),
		}
		for option := range slices.Values(options) {
			option(mm)
		}
		q.MultiMatch = mm
	}
}

// MultiMatchOption is a functional option to apply to a [MultiMatchQuery].
type MultiMatchOption func(*opensearchapi.CommonQueryDSLMultiMatchQuery)

// WithMultiMatchFuzziness option sets the fuzziness value for the [MultiMatchQuery].
func WithMultiMatchFuzziness(fuzz string) MultiMatchOption {
	return func(m *opensearchapi.CommonQueryDSLMultiMatchQuery) {
		m.Fuzziness = &fuzz
	}
}

// WithMultiMatchSlop option sets the sloppiness value for the [MultiMatchQuery].
func WithMultiMatchSlop(slop int) MultiMatchOption {
	return func(m *opensearchapi.CommonQueryDSLMultiMatchQuery) {
		m.Slop = &slop
	}
}

const (
	// MultiMatchBestFields (default) returns documents that match any field. Uses the _score of the best-matching field.
	MultiMatchBestFields MultiMatchType = "best_fields"
	// MultiMatchMostFields returns documents that match any field. Uses the sum of the scores of all matching fields.
	MultiMatchMostFields MultiMatchType = "most_fields"
	// MultiMatchCrossFields treats fields that have the same analyzer as one field and searches for each term in any of them.
	MultiMatchCrossFields MultiMatchType = "cross_fields"
	// MultiMatchPhrase runs a match_phrase query on each field. Uses the _score of the best-matching field.
	MultiMatchPhrase MultiMatchType = "phrase"
	// MultiMatchPhrasePrefix runs a match_phrase_prefix query on each field. Uses the _score of the best-matching field.
	MultiMatchPhrasePrefix MultiMatchType = "phrase_prefix"
	// MultiMatchBoolPrefix runs a match_bool_prefix query on each field. Uses the sum of the scores of all matching fields.
	MultiMatchBoolPrefix MultiMatchType = "bool_prefix"
)

// MultiMatchType specifies the type of [MultiMatchQuery] to perform.
//
// https://docs.opensearch.org/latest/query-dsl/full-text/multi-match/#multi-match-query-types
type MultiMatchType string

func (t MultiMatchType) String() string {
	return string(t)
}

// WithMultiMatchType option defines the type of multimatch to perform. Defaullts to [MultiMatchBestFields] if this
// option is not specified.
func WithMultiMatchType(typ MultiMatchType) MultiMatchOption {
	return func(m *opensearchapi.CommonQueryDSLMultiMatchQuery) {
		m.Type = new(typ.String())
	}
}

func MatchPhrasePrefixQuery(query, field string) QueryOption {
	return func(q *opensearchapi.CommonQueryDSLQueryContainer) {
		fieldValue := newFieldValue(query)
		if fieldValue == nil {
			return
		}
		if q.MatchPhrasePrefix == nil {
			q.MatchPhrasePrefix = make(map[string]opensearchapi.CommonQueryDSLMatchPhrasePrefixQuery)
		}
		q.MatchPhrasePrefix[field] = opensearchapi.NewCommonQueryDSLMatchPhrasePrefixQueryFromString(query)
	}
}

// SearchAsYouTypeQuery uses a [MultiMatchQuery] to perform search-as-you-type suggestion matches on a field configured with
// a "search_as_you_type" mapping.
//
// https://docs.opensearch.org/latest/mappings/supported-field-types/search-as-you-type/
func SearchAsYouTypeQuery(query, field string) QueryOption {
	if query == "" {
		return nil
	}
	return MatchPhrasePrefixQuery(query, field+".search")
}

func SimpleQueryStringQuery(query string, fields []string, options ...SimpleQueryStringQueryOption) QueryOption {
	return func(q *opensearchapi.CommonQueryDSLQueryContainer) {
		if query == "" {
			return
		}
		qs := &opensearchapi.CommonQueryDSLSimpleQueryStringQuery{
			Query:  query,
			Fields: fields,
		}
		for option := range slices.Values(options) {
			option(qs)
		}
		q.SimpleQueryString = qs
	}
}

type SimpleQueryStringQueryOption func(*opensearchapi.CommonQueryDSLSimpleQueryStringQuery)

func WithSimpleQueryStringQueryOperator(op Operator) SimpleQueryStringQueryOption {
	return func(q *opensearchapi.CommonQueryDSLSimpleQueryStringQuery) {
		q.DefaultOperator = new(op.String())
	}
}

// ExistsQuery matches documents that have the given field.
//
// https://docs.opensearch.org/latest/query-dsl/term/exists/
func ExistsQuery(field string, options ...CommonQueryOption) QueryOption {
	return func(q *opensearchapi.CommonQueryDSLQueryContainer) {
		q.Exists = &opensearchapi.CommonQueryDSLExistsQuery{
			Field: field,
		}
		for option := range slices.Values(options) {
			option(&q.Exists.CommonQueryDSLQueryBase)
		}
	}
}

// DateRangeQuery matches documents with a date field within the given range.
//
// https://docs.opensearch.org/latest/query-dsl/term/range/
func DateRangeQuery(field string, value DateRange, options ...DateRangeOption) QueryOption {
	return func(q *opensearchapi.CommonQueryDSLQueryContainer) {
		drq := &opensearchapi.CommonQueryDSLDateRangeQuery{}
		// Set range bounds.
		if value.Lower != nil {
			var lowerStr string
			switch v := value.Lower.(type) {
			case time.Time:
				lowerStr = v.UTC().Format(time.RFC3339Nano)
			case string:
				lowerStr = v
			}
			if value.IncludeLower {
				drq.Gte = &lowerStr
			} else {
				drq.Gt = &lowerStr
			}
		}
		if value.Upper != nil {
			var upperStr string
			switch v := value.Upper.(type) {
			case time.Time:
				upperStr = v.UTC().Format(time.RFC3339Nano)
			case string:
				upperStr = v
			}
			if value.IncludeUpper {
				drq.Lte = &upperStr
			} else {
				drq.Lt = &upperStr
			}
		}

		// Add options.
		for option := range slices.Values(options) {
			option(drq)
		}
		if q.Range == nil {
			q.Range = make(map[string]opensearchapi.CommonQueryDSLRangeQuery)
		}
		q.Range[field] = opensearchapi.NewCommonQueryDSLRangeQueryFromDateRangeQuery(*drq)
	}
}

// DateRange contains the parameters for defining a [DateRangeQuery].
type DateRange struct {
	Lower        any
	IncludeLower bool
	Upper        any
	IncludeUpper bool
}

// DateRangeOption is a functional option to configure a [DateRangeQuery].
type DateRangeOption func(*opensearchapi.CommonQueryDSLDateRangeQuery)

// WithDateQueryName option wraps [WithQueryName].
func WithDateQueryName(name string) BoolQueryOption {
	return func(q *opensearchapi.CommonQueryDSLBoolQuery) {
		WithQueryName(name)(&q.CommonQueryDSLQueryBase)
	}
}

// WithDateQueryBoost option wraps [WithQueryBoost].
func WithDateQueryBoost(boost float32) BoolQueryOption {
	return func(q *opensearchapi.CommonQueryDSLBoolQuery) {
		WithQueryBoost(boost)(&q.CommonQueryDSLQueryBase)
	}
}

// WithDateFormat option specifies a date format other than the field’s mapped format to use in the query.
func WithDateFormat(format string) DateRangeOption {
	return func(q *opensearchapi.CommonQueryDSLDateRangeQuery) {
		q.Format = &format
	}
}

// WithTimezone option specifies the timezone of values used in the query. They will be converted to UTC when querying
// the field.
func WithTimezone(tz string) DateRangeOption {
	return func(q *opensearchapi.CommonQueryDSLDateRangeQuery) {
		q.TimeZone = &tz
	}
}

// SinceQuery matches documents with a datetime field that has a value equal to or greater than the given value. This is
// a wrapper around [DateRangeQuery].
func SinceQuery(field string, since any, options ...DateRangeOption) QueryOption {
	return func(q *opensearchapi.CommonQueryDSLQueryContainer) {
		DateRangeQuery(field, DateRange{
			Lower:        since,
			IncludeLower: true,
		}, options...)(q)
	}
}

// BeforeQuery matches documents with a datetime field that has a value equal to or less than the given value.  This is
// a wrapper around [DateRangeQuery].
func BeforeQuery(field string, before any, options ...DateRangeOption) QueryOption {
	return func(q *opensearchapi.CommonQueryDSLQueryContainer) {
		DateRangeQuery(field, DateRange{
			Upper:        before,
			IncludeUpper: true,
		}, options...)(q)
	}
}

// DistanceFeatureDateQuery boosts the relevance of documents that are closer to a specific date.
//
// https://docs.opensearch.org/latest/query-dsl/specialized/distance-feature/
func DistanceFeatureDateQuery(field, origin, pivot string) QueryOption {
	return func(q *opensearchapi.CommonQueryDSLQueryContainer) {
		q.DistanceFeature = new(opensearchapi.NewCommonQueryDSLDistanceFeatureQueryFromObject1(
			opensearchapi.CommonQueryDSLDistanceFeatureQueryObject1{
				Field:  field,
				Origin: origin,
				Pivot:  pivot,
			},
		))
	}
}

// BoolQuery constructs a boolean query from the given option to match documents.
//
// https://docs.opensearch.org/latest/query-dsl/compound/bool/
func BoolQuery(options ...BoolQueryOption) QueryOption {
	return func(q *opensearchapi.CommonQueryDSLQueryContainer) {
		if len(options) == 0 {
			return
		}
		boolQuery := &opensearchapi.CommonQueryDSLBoolQuery{}
		for option := range slices.Values(options) {
			if option == nil {
				continue
			}
			option(boolQuery)
		}
		if !reflect.DeepEqual(boolQuery, &opensearchapi.CommonQueryDSLBoolQuery{}) {
			q.Bool = boolQuery
		}
	}
}

// BoolQueryOption is a functional option to construct a [BoolQuery].
type BoolQueryOption func(*opensearchapi.CommonQueryDSLBoolQuery)

// WithBoolQueryName option wraps [WithQueryName].
func WithBoolQueryName(name string) BoolQueryOption {
	return func(q *opensearchapi.CommonQueryDSLBoolQuery) {
		WithQueryName(name)(&q.CommonQueryDSLQueryBase)
	}
}

// WithBoolQueryBoost option wraps [WithQueryBoost].
func WithBoolQueryBoost(boost float32) BoolQueryOption {
	return func(q *opensearchapi.CommonQueryDSLBoolQuery) {
		WithQueryBoost(boost)(&q.CommonQueryDSLQueryBase)
	}
}

// WithBoolMinimumShouldMatch option sets the minimum number of Should clauses that must match.
func WithBoolMinimumShouldMatch(min int) BoolQueryOption {
	return func(q *opensearchapi.CommonQueryDSLBoolQuery) {
		// Ignore zero value.
		if min == 0 {
			return
		}
		q.MinimumShouldMatch = new(opensearchapi.NewMinimumShouldMatchFromInt(min))
	}
}

// WithBoolFilter option defines queries that will be placed within a bool filter clause.
func WithBoolFilter(queries ...QueryOption) BoolQueryOption {
	return func(q *opensearchapi.CommonQueryDSLBoolQuery) {
		if len(queries) == 0 {
			return
		}
		filters := make([]opensearchapi.CommonQueryDSLQueryContainer, 0)
		for query := range slices.Values(queries) {
			if query == nil {
				continue
			}
			container := opensearchapi.CommonQueryDSLQueryContainer{}
			query(&container)
			if !reflect.DeepEqual(container, opensearchapi.CommonQueryDSLQueryContainer{}) {
				filters = append(filters, container)
			}
		}
		if len(filters) == 0 {
			return
		}
		clause := opensearchapi.NewCommonQueryDSLBoolQueryFilterFromArray(filters)
		if !reflect.DeepEqual(&clause, &opensearchapi.CommonQueryDSLBoolQueryFilter{}) {
			q.Filter = &clause
		}
	}
}

// WithBoolMust option defines queries that will be placed within a bool must clause.
func WithBoolMust(queries ...QueryOption) BoolQueryOption {
	return func(q *opensearchapi.CommonQueryDSLBoolQuery) {
		if len(queries) == 0 {
			return
		}
		musts := make([]opensearchapi.CommonQueryDSLQueryContainer, 0)
		for query := range slices.Values(queries) {
			if query == nil {
				continue
			}
			container := opensearchapi.CommonQueryDSLQueryContainer{}
			query(&container)
			if !reflect.DeepEqual(container, opensearchapi.CommonQueryDSLQueryContainer{}) {
				musts = append(musts, container)
			}
		}
		if len(musts) == 0 {
			return
		}
		clause := opensearchapi.NewCommonQueryDSLBoolQueryMustFromArray(musts)
		if !reflect.DeepEqual(&clause, &opensearchapi.CommonQueryDSLBoolQueryMust{}) {
			q.Must = &clause
		}
	}
}

// WithBoolMustNot option defines queries that will be placed within a bool must_not clause.
func WithBoolMustNot(queries ...QueryOption) BoolQueryOption {
	return func(q *opensearchapi.CommonQueryDSLBoolQuery) {
		if len(queries) == 0 {
			return
		}
		mustNots := make([]opensearchapi.CommonQueryDSLQueryContainer, 0)
		for query := range slices.Values(queries) {
			if query == nil {
				continue
			}
			container := opensearchapi.CommonQueryDSLQueryContainer{}
			query(&container)
			if !reflect.DeepEqual(container, opensearchapi.CommonQueryDSLQueryContainer{}) {
				mustNots = append(mustNots, container)
			}
		}
		if len(mustNots) == 0 {
			return
		}
		clause := opensearchapi.NewCommonQueryDSLBoolQueryMustNotFromArray(mustNots)
		if !reflect.DeepEqual(&clause, &opensearchapi.CommonQueryDSLBoolQueryMustNot{}) {
			q.MustNot = &clause
		}
	}
}

// WithBoolShould option defines queries that will be placed within a bool should clause.
func WithBoolShould(queries ...QueryOption) BoolQueryOption {
	return func(q *opensearchapi.CommonQueryDSLBoolQuery) {
		if len(queries) == 0 {
			return
		}
		shoulds := make([]opensearchapi.CommonQueryDSLQueryContainer, 0)
		for query := range slices.Values(queries) {
			if query == nil {
				continue
			}
			container := opensearchapi.CommonQueryDSLQueryContainer{}
			query(&container)
			if !reflect.DeepEqual(container, opensearchapi.CommonQueryDSLQueryContainer{}) {
				shoulds = append(shoulds, container)
			}
		}
		if len(shoulds) == 0 {
			return
		}
		clause := opensearchapi.NewCommonQueryDSLBoolQueryShouldFromArray(shoulds)
		if !reflect.DeepEqual(&clause, &opensearchapi.CommonQueryDSLBoolQueryShould{}) {
			q.Should = &clause
		}
	}
}

// HybridQuery builds a hybrid query from the filter and queries.
//
// https://docs.opensearch.org/latest/vector-search/ai-search/hybrid-search/index/
func HybridQuery(filters QueryOption, queries ...QueryOption) QueryOption {
	return func(q *opensearchapi.CommonQueryDSLQueryContainer) {
		hybrid := &opensearchapi.CommonQueryDSLHybridQuery{
			Queries: make([]opensearchapi.CommonQueryDSLQueryContainer, 0),
		}
		if filters != nil {
			hybrid.Filter = &opensearchapi.CommonQueryDSLQueryContainer{}
			filters(hybrid.Filter)
		}
		for queryOption := range slices.Values(queries) {
			q := &opensearchapi.CommonQueryDSLQueryContainer{}
			queryOption(q)
			if !reflect.DeepEqual(q, &opensearchapi.CommonQueryDSLQueryContainer{}) {
				hybrid.Queries = append(hybrid.Queries, *q)
			}
		}
		q.Hybrid = hybrid
	}
}

// MoreLikeThisQuery builds a more_like_this query against the given fields using the given options.
//
// https://docs.opensearch.org/latest/query-dsl/specialized/more-like-this/
func MoreLikeThisQuery(fields []string, options ...MoreLikeThisQueryOption) QueryOption {
	return func(q *opensearchapi.CommonQueryDSLQueryContainer) {
		mlt := &opensearchapi.CommonQueryDSLMoreLikeThisQuery{
			Fields: fields,
		}
		for option := range slices.Values(options) {
			option(mlt)
		}
		q.MoreLikeThis = mlt
	}
}

// MoreLikeThisQueryOption is a functional option to apply to a [MoreLikeThisQuery].
type MoreLikeThisQueryOption func(*opensearchapi.CommonQueryDSLMoreLikeThisQuery)

// WithMoreLikeThisQueryLikeDocIDs option sets the existing document IDs for which to find similar documents.
func WithMoreLikeThisQueryLikeDocIDs(ids ...string) MoreLikeThisQueryOption {
	return func(mlt *opensearchapi.CommonQueryDSLMoreLikeThisQuery) {
		likes := make([]opensearchapi.CommonQueryDSLLike, 0, len(ids))
		for id := range slices.Values(ids) {
			like := opensearchapi.NewCommonQueryDSLLikeFromLikeDocument(
				opensearchapi.CommonQueryDSLLikeDocument{ID: &id},
			)
			likes = append(likes, like)
		}
		mlt.Like = opensearchapi.NewCommonQueryDSLMoreLikeThisQueryLikeFromArray(likes)
	}
}

// WithMoreLikeThisQueryMinTermFreq option sets the minimum term frequency below which the terms are ignored from the
// input document.
func WithMoreLikeThisQueryMinTermFreq(freq int) MoreLikeThisQueryOption {
	return func(mlt *opensearchapi.CommonQueryDSLMoreLikeThisQuery) {
		mlt.MinTermFreq = &freq
	}
}

// WithMoreLikeThisQueryMinDocFreq option sets the minimum document frequency below which the terms are ignored from the
// input document.
func WithMoreLikeThisQueryMinDocFreq(freq int) MoreLikeThisQueryOption {
	return func(mlt *opensearchapi.CommonQueryDSLMoreLikeThisQuery) {
		mlt.MinDocFreq = &freq
	}
}

// WithMoreLikeThisQueryMinWordLen option sets the minimum word length below which the terms are ignored.
func WithMoreLikeThisQueryMinWordLen(length int) MoreLikeThisQueryOption {
	return func(mlt *opensearchapi.CommonQueryDSLMoreLikeThisQuery) {
		mlt.MinWordLength = &length
	}
}

// WithMoreLikeThisQueryMaxQueryTerms option sets the maximum number of query terms that can be selected.
func WithMoreLikeThisQueryMaxQueryTerms(terms int) MoreLikeThisQueryOption {
	return func(mlt *opensearchapi.CommonQueryDSLMoreLikeThisQuery) {
		mlt.MaxQueryTerms = &terms
	}
}

// CommonQueryOption is a functional option to set common query options. Specific queries will usually wrap this option.
type CommonQueryOption func(*opensearchapi.CommonQueryDSLQueryBase)

// WithQueryName option defines a friendly name for the query that can be referenced in the response.
func WithQueryName(name string) CommonQueryOption {
	return func(b *opensearchapi.CommonQueryDSLQueryBase) {
		b.Name = &name
	}
}

// WithQueryBoost option defines a boost value to this query to increase or decrease its score relative to other
// matches.
func WithQueryBoost(boost float32) CommonQueryOption {
	return func(b *opensearchapi.CommonQueryDSLQueryBase) {
		b.Boost = &boost
	}
}
