/*
 * Copyright (c) 2026 Immanent Tech
 * SPDX-License-Identifier: AGPL-3.0-or-later
 */

package search

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/opensearch-project/opensearch-go/v5/opensearchapi"

	"github.com/immanent-tech/foragd/providers/opensearch"
)

type Aggregate = opensearchapi.CommonAggregationsAggregate

// ExtractAggregation extracts the aggregation called name as type T, picking the matching As* method on
// [opensearchapi.CommonAggregationsAggregate] from T alone.
//
//	terms, err := resp.ExtractAggregation[opensearchapi.CommonAggregationsStringTermsAggregate]("by_status")
//
// The union carries no discriminator, so T must be the type produced by the aggregation you requested. Where several
// As* methods return the same Go type (avg/max/min/sum/... all return
// [opensearchapi.CommonAggregationsSingleMetricAggregateBase]) they share the same wire shape and required-key check,
// so the first is used.
//
// If the response was requested with typed_keys=true, the map key is prefixed ("sterms#by_status"); Get matches on
// either form.
//
//nolint:gocyclo,cyclop,funlen // this is always going to be complex and long.
func ExtractAggregation[T any](
	name string,
	aggs map[string]opensearchapi.CommonAggregationsAggregate,
) (T, error) {
	var zero T

	agg, ok := lookup(aggs, name) // local copy: As* have pointer receivers, map values aren't addressable
	if !ok {
		return zero, fmt.Errorf("%w: not found: %q", opensearch.ErrExtractAggregation, name)
	}
	if agg.IsZero() {
		return zero, fmt.Errorf("%w: %q", opensearch.ErrAggregationEmpty, name)
	}

	var (
		v   any
		err error
	)
	switch any(zero).(type) {
	// ---- metrics ----
	case opensearchapi.CommonAggregationsSingleMetricAggregateBase: // avg, max, min, sum, value_count, simple_value, median_absolute_deviation, weighted_avg
		v, err = agg.AsAvg()
	case opensearchapi.CommonAggregationsCardinalityAggregate:
		v, err = agg.AsCardinality()
	case opensearchapi.CommonAggregationsCumulativeCardinalityAggregate: // AsSimpleLongValue
		v, err = agg.AsSimpleLongValue()
	case opensearchapi.CommonAggregationsStatsAggregateBase: // stats, stats_bucket
		v, err = agg.AsStats()
	case opensearchapi.CommonAggregationsExtendedStatsAggregateBase: // extended_stats, extended_stats_bucket
		v, err = agg.AsExtendedStats()
	case opensearchapi.CommonAggregationsPercentilesAggregateBase: // percentiles/ranks (hdr, tdigest), percentiles_bucket
		v, err = agg.AsTDigestPercentiles()
	case opensearchapi.CommonAggregationsBoxPlotAggregate:
		v, err = agg.AsBoxPlot()
	case opensearchapi.CommonAggregationsBucketMetricValueAggregate:
		v, err = agg.AsBucketMetricValue()
	case opensearchapi.CommonAggregationsDerivativeAggregate:
		v, err = agg.AsDerivative()
	case opensearchapi.CommonAggregationsGeoBoundsAggregate:
		v, err = agg.AsGeoBounds()
	case opensearchapi.CommonAggregationsGeoCentroidAggregate:
		v, err = agg.AsGeoCentroid()
	case opensearchapi.CommonAggregationsMatrixStatsAggregate:
		v, err = agg.AsMatrixStats()
	case opensearchapi.CommonAggregationsRateAggregate:
		v, err = agg.AsRate()
	case opensearchapi.CommonAggregationsScriptedMetricAggregate:
		v, err = agg.AsScriptedMetric()
	case opensearchapi.CommonAggregationsTTestAggregate:
		v, err = agg.AsTTest()
	case opensearchapi.CommonAggregationsTopHitsAggregate:
		v, err = agg.AsTopHits()

	// ---- single-bucket ----
	case opensearchapi.CommonAggregationsSingleBucketAggregateBase: // filter, global, missing, nested, reverse_nested, parent, children, sampler
		v, err = agg.AsFilter()

	// ---- multi-bucket ----
	case opensearchapi.CommonAggregationsAdjacencyMatrixAggregate:
		v, err = agg.AsAdjacencyMatrix()
	case opensearchapi.CommonAggregationsAutoDateHistogramAggregate:
		v, err = agg.AsAutoDateHistogram()
	case opensearchapi.CommonAggregationsCompositeAggregate:
		v, err = agg.AsComposite()
	case opensearchapi.CommonAggregationsDateHistogramAggregate:
		v, err = agg.AsDateHistogram()
	case opensearchapi.CommonAggregationsFiltersAggregate:
		v, err = agg.AsFilters()
	case opensearchapi.CommonAggregationsGeoHashGridAggregate:
		v, err = agg.AsGeohashGrid()
	case opensearchapi.CommonAggregationsGeoTileGridAggregate:
		v, err = agg.AsGeotileGrid()
	case opensearchapi.CommonAggregationsHistogramAggregate:
		v, err = agg.AsHistogram()
	case opensearchapi.CommonAggregationsIPRangeAggregate:
		v, err = agg.AsIPRange()
	case opensearchapi.CommonAggregationsMultiBucketAggregateBaseRangeBucket: // range, date_range, geo_distance
		v, err = agg.AsRange()
	case opensearchapi.CommonAggregationsMultiTermsAggregate:
		v, err = agg.AsMultiTerms()
	case opensearchapi.CommonAggregationsVariableWidthHistogramAggregate:
		v, err = agg.AsVariableWidthHistogram()

	// ---- terms family ----
	case opensearchapi.CommonAggregationsStringTermsAggregate:
		v, err = agg.AsSTerms()
	case opensearchapi.CommonAggregationsLongTermsAggregate:
		v, err = agg.AsLTerms()
	case opensearchapi.CommonAggregationsDoubleTermsAggregate:
		v, err = agg.AsDTerms()
	case opensearchapi.CommonAggregationsUnsignedLongTermsAggregate:
		v, err = agg.AsULTerms()
	case opensearchapi.CommonAggregationsUnmappedTermsAggregate:
		v, err = agg.AsUMTerms()
	case opensearchapi.CommonAggregationsStringRareTermsAggregate:
		v, err = agg.AsSRareTerms()
	case opensearchapi.CommonAggregationsLongRareTermsAggregate:
		v, err = agg.AsLRareTerms()
	case opensearchapi.CommonAggregationsUnmappedRareTermsAggregate:
		v, err = agg.AsUMRareTerms()
	case opensearchapi.CommonAggregationsSignificantStringTermsAggregate:
		v, err = agg.AsSigSTerms()
	case opensearchapi.CommonAggregationsSignificantLongTermsAggregate:
		v, err = agg.AsSigLTerms()
	case opensearchapi.CommonAggregationsUnmappedSignificantTermsAggregate:
		v, err = agg.AsUMSigTerms()

	default:
		return zero, fmt.Errorf("%w: unsupported type: %T", opensearch.ErrExtractAggregation, zero)
	}
	if err != nil {
		return zero, fmt.Errorf("aggregation %q as %T: %w", name, zero, err)
	}
	return v.(T), nil
}

// MustGetAggregation is Get that panics on error. Handy in tests.
func MustGetAggregation[T any](name string, aggs map[string]opensearchapi.CommonAggregationsAggregate) T {
	v, err := ExtractAggregation[T](name, aggs)
	if err != nil {
		panic(err)
	}
	return v
}

// lookup finds name directly, or as a typed_keys entry ("<type>#<name>").
func lookup(m map[string]Aggregate, name string) (Aggregate, bool) {
	if a, ok := m[name]; ok {
		return a, true
	}
	suffix := "#" + name
	for k, a := range m {
		if strings.HasSuffix(k, suffix) {
			return a, true
		}
	}
	return Aggregate{}, false
}

type AggregationOption func(*opensearchapi.CommonAggregationsAggregationContainer)

// WithChildAggregation option defines a child [AggregationOption]. Can be nested.
func WithChildAggregation(name string, options ...AggregationOption) AggregationOption {
	return func(a *opensearchapi.CommonAggregationsAggregationContainer) {
		if a.Aggregations == nil {
			a.Aggregations = make(map[string]opensearchapi.CommonAggregationsAggregationContainer)
		}
		agg := opensearchapi.CommonAggregationsAggregationContainer{}
		for option := range slices.Values(options) {
			option(&agg)
		}
		a.Aggregations[name] = agg
	}
}

// TermsAggregation dynamically creates a bucket for each unique term of a field.
//
// https://docs.opensearch.org/latest/aggregations/bucket/terms/
func TermsAggregation(options ...TermsAggregationOption) AggregationOption {
	return func(a *opensearchapi.CommonAggregationsAggregationContainer) {
		terms := &opensearchapi.CommonAggregationsTermsAggregationFields{}
		for option := range slices.Values(options) {
			option(terms)
		}
		a.Terms = terms
	}
}

// TermsAggregationOption is a functional option applied to a [TermsAggregation].
type TermsAggregationOption func(*opensearchapi.CommonAggregationsTermsAggregationFields)

// WithTermsAggregationField option specifies the field to aggregate on. Must be a keyword, numeric, ip, boolean, or
// date field. A text field can be used only if fielddata is enabled for it, which can use significant memory. Either
// field or script is required.
func WithTermsAggregationField(field string) TermsAggregationOption {
	return func(a *opensearchapi.CommonAggregationsTermsAggregationFields) {
		a.Field = &field
	}
}

// WithTermsAggregationSize option is the number of buckets to return. Default is 10 if this option is not specified.
func WithTermsAggregationSize(size int) TermsAggregationOption {
	return func(a *opensearchapi.CommonAggregationsTermsAggregationFields) {
		a.Size = &size
	}
}

// WithTermsAggregationMinDocCount option sets the minimum document count for a bucket to be included in the response.
// Default is 1 if this option is not specified.
func WithTermsAggregationMinDocCount(count int64) TermsAggregationOption {
	return func(a *opensearchapi.CommonAggregationsTermsAggregationFields) {
		a.MinDocCount = &count
	}
}

// WithTermsAggregationExclude option filters which term values cannot create buckets. Accepts a regex string or an
// array of exact values.
func WithTermsAggregationExclude(values ...string) TermsAggregationOption {
	return func(a *opensearchapi.CommonAggregationsTermsAggregationFields) {
		a.Exclude = new(opensearchapi.NewCommonAggregationsTermsExcludeFromArray(values))
	}
}

func TopHitsAggregation(options ...TopHitsAggregationOption) AggregationOption {
	return func(a *opensearchapi.CommonAggregationsAggregationContainer) {
		topHits := &opensearchapi.CommonAggregationsTopHitsAggregation{}
		for option := range slices.Values(options) {
			option(topHits)
		}
		a.TopHits = topHits
	}
}

type TopHitsAggregationOption func(*opensearchapi.CommonAggregationsTopHitsAggregation)

func WithTopHitsAggregationSize(size int) TopHitsAggregationOption {
	return func(a *opensearchapi.CommonAggregationsTopHitsAggregation) {
		a.Size = &size
	}
}

func WithTopHitsAggregationSort(sort *Sorting) TopHitsAggregationOption {
	return func(a *opensearchapi.CommonAggregationsTopHitsAggregation) {
		a.Sort = sort.ToSort()
	}
}

// FiltersAggregation creates multiple buckets, each associated with a named or anonymous filter query.
//
// https://docs.opensearch.org/latest/aggregations/bucket/filters/
func FiltersAggregation(options ...FiltersAggregationOption) AggregationOption {
	return func(a *opensearchapi.CommonAggregationsAggregationContainer) {
		fields := &opensearchapi.CommonAggregationsFiltersAggregationFields{}
		for option := range slices.Values(options) {
			option(fields)
		}
		a.Filters = fields
	}
}

// FiltersAggregationOption is a functional option applied to a [FiltersAggregation].
type FiltersAggregationOption func(*opensearchapi.CommonAggregationsFiltersAggregationFields)

// WithFiltersAggregationFilters option defines named filters that will become the buckets of the [FiltersAggregation].
func WithFiltersAggregationFilters(filters map[string]QueryOption) FiltersAggregationOption {
	return func(a *opensearchapi.CommonAggregationsFiltersAggregationFields) {
		if len(filters) > 0 {
			queries := make(map[string]json.RawMessage)
			for key, query := range filters {
				f := opensearchapi.CommonQueryDSLQueryContainer{}
				query(&f)
				data, err := json.Marshal(&f)
				if err != nil {
					continue
				}
				queries[key] = data
			}
			a.Filters = new(opensearchapi.NewCommonAggregationsBucketsQueryContainerFromMap(queries))
		}
	}
}

// RareTermsAggregation is a bucket aggregation that identifies infrequent terms in a dataset.
func RareTermsAggregation(options ...RareTermsAggregationOption) AggregationOption {
	return func(a *opensearchapi.CommonAggregationsAggregationContainer) {
		terms := &opensearchapi.CommonAggregationsRareTermsAggregationFields{}
		for option := range slices.Values(options) {
			option(terms)
		}
		a.RareTerms = terms
	}
}

// RareTermsAggregationOption is a functional option applied to a [RareTermsAggregation].
type RareTermsAggregationOption func(*opensearchapi.CommonAggregationsRareTermsAggregationFields)

func WithRareTermsAggregationField(field string) RareTermsAggregationOption {
	return func(a *opensearchapi.CommonAggregationsRareTermsAggregationFields) {
		a.Field = &field
	}
}

func WithRareTermsAggregationMaxDocCount(size int64) RareTermsAggregationOption {
	return func(a *opensearchapi.CommonAggregationsRareTermsAggregationFields) {
		a.MaxDocCount = &size
	}
}

func WithRareTermsAggregationExclude(values ...string) RareTermsAggregationOption {
	return func(a *opensearchapi.CommonAggregationsRareTermsAggregationFields) {
		a.Exclude = new(opensearchapi.NewCommonAggregationsTermsExcludeFromArray(values))
	}
}

func DateHistogramAggregation(field string, options ...DateHistogramAggregationOption) AggregationOption {
	return func(a *opensearchapi.CommonAggregationsAggregationContainer) {
		histo := &opensearchapi.CommonAggregationsDateHistogramAggregationFields{
			Field: &field,
		}
		for option := range slices.Values(options) {
			option(histo)
		}
		a.DateHistogram = histo
	}
}

type DateHistogramAggregationOption func(*opensearchapi.CommonAggregationsDateHistogramAggregationFields)

func WithDateHistogramAggregationCalendarInterval(interval string) DateHistogramAggregationOption {
	return func(a *opensearchapi.CommonAggregationsDateHistogramAggregationFields) {
		a.CalendarInterval = &interval
	}
}

func WithDateHistogramAggregationFormat(format string) DateHistogramAggregationOption {
	return func(a *opensearchapi.CommonAggregationsDateHistogramAggregationFields) {
		a.Format = &format
	}
}

// MaxAggregation returns the maximum value of a field.
//
// https://docs.opensearch.org/latest/aggregations/metric/maximum/
func MaxAggregation(field string, options ...MetricAggregationOption) AggregationOption {
	return func(a *opensearchapi.CommonAggregationsAggregationContainer) {
		maxAgg := &opensearchapi.CommonAggregationsMaxAggregation{
			Field: &field,
		}
		for option := range slices.Values(options) {
			option(&maxAgg.CommonAggregationsFormatMetricAggregationBase)
		}
		a.Max = maxAgg
	}
}

// MetricAggregationOption is a functional option for metric aggregations (max, min, etc.).
type MetricAggregationOption func(*opensearchapi.CommonAggregationsFormatMetricAggregationBase)

func WithMetricAggregationMissingValue[V any](value V) MetricAggregationOption {
	return func(a *opensearchapi.CommonAggregationsFormatMetricAggregationBase) {
		a.Missing = newFieldValue(value)
	}
}

func AverageBucketAggregation(options ...PipelineAggregationOption) AggregationOption {
	return func(a *opensearchapi.CommonAggregationsAggregationContainer) {
		avgBucket := &opensearchapi.CommonAggregationsPipelineAggregationBase{}
		for option := range slices.Values(options) {
			option(avgBucket)
		}
		a.AvgBucket = avgBucket
	}
}

type PipelineAggregationOption func(*opensearchapi.CommonAggregationsPipelineAggregationBase)

func WithPipelineAggregationBucketsPath(path string) PipelineAggregationOption {
	return func(a *opensearchapi.CommonAggregationsPipelineAggregationBase) {
		a.BucketsPath = new(opensearchapi.NewCommonAggregationsBucketsPathFromString(path))
	}
}

// DiversifiedSamplerAggregation is a filtering aggregation that limits subaggregation processing to a sample of
// top-scoring documents while ensuring the sample contains diverse content.
//
// https://docs.opensearch.org/latest/aggregations/bucket/diversified-sampler/
func DiversifiedSamplerAggregation(options ...DiversifiedSamplerAggregationOption) AggregationOption {
	return func(a *opensearchapi.CommonAggregationsAggregationContainer) {
		sampler := &opensearchapi.CommonAggregationsDiversifiedSamplerAggregationFields{}
		for option := range slices.Values(options) {
			option(sampler)
		}
		a.DiversifiedSampler = sampler
	}
}

// DiversifiedSamplerAggregationOption is a functional option applied to a [DiversifiedSamplerAggregation].
type DiversifiedSamplerAggregationOption func(*opensearchapi.CommonAggregationsDiversifiedSamplerAggregationFields)

// WithDiversifiedSamplerAggregationField option sets the field used for deduplication. Must produce a single value per
// document.
func WithDiversifiedSamplerAggregationField(field string) DiversifiedSamplerAggregationOption {
	return func(a *opensearchapi.CommonAggregationsDiversifiedSamplerAggregationFields) {
		a.Field = &field
	}
}

// WithDiversifiedSamplerAggregationShardSize options is the maximum number of top-scoring documents collected on each
// shard.
func WithDiversifiedSamplerAggregationShardSize(size int) DiversifiedSamplerAggregationOption {
	return func(a *opensearchapi.CommonAggregationsDiversifiedSamplerAggregationFields) {
		a.ShardSize = &size
	}
}

// WithDiversifiedSamplerAggregationMaxDocsPerValue option is the cap on how many documents sharing the same
// deduplication value can enter the sample on each shard. Default is 1, so the sample contains at most one document for
// each value.
func WithDiversifiedSamplerAggregationMaxDocsPerValue(max int) DiversifiedSamplerAggregationOption {
	return func(a *opensearchapi.CommonAggregationsDiversifiedSamplerAggregationFields) {
		a.MaxDocsPerValue = &max
	}
}
