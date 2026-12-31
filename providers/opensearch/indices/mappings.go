// Copyright 2026 Joshua Rich <joshua.rich@gmail.com>.
// SPDX-License-Identifier: 	AGPL-3.0-or-later

package indices

import (
	"context"
	"slices"

	"github.com/opensearch-project/opensearch-go/v5/opensearchapi"

	"github.com/immanent-tech/foragd/providers/opensearch"
)

// Mappings is an index mapping definition.
type Mappings map[string]opensearchapi.CommonMappingProperty

// NewMappings creates a set of mappings. The [Mappings] object created can be used in template creation or for mapping
// update requests.
func NewMappings(options ...MappingOption) Mappings {
	mappings := make(Mappings)
	for option := range slices.Values(options) {
		option(mappings)
	}
	return mappings
}

// MappingOption is a functional option applied to Mappings.
type MappingOption func(Mappings)

// WithMapping option adds a new mapping of type O.
func WithMapping[O any](name string, options ...func(*O)) MappingOption {
	return func(m Mappings) {
		settings := new(O)
		for option := range slices.Values(options) {
			option(settings)
		}
		// TODO: add all used mapping properties.
		switch value := any(settings).(type) {
		case *opensearchapi.CommonMappingTextProperty:
			m[name] = opensearchapi.NewCommonMappingPropertyFromTextProperty(*value)
		case *opensearchapi.CommonMappingSemanticProperty:
			m[name] = opensearchapi.NewCommonMappingPropertyFromSemanticProperty(*value)
		case *opensearchapi.CommonMappingKeywordProperty:
			m[name] = opensearchapi.NewCommonMappingPropertyFromKeywordProperty(*value)
		case *opensearchapi.CommonMappingSearchAsYouTypeProperty:
			m[name] = opensearchapi.NewCommonMappingPropertyFromSearchAsYouTypeProperty(*value)
		case *opensearchapi.CommonMappingDateNanosProperty:
			m[name] = opensearchapi.NewCommonMappingPropertyFromDateNanosProperty(*value)
		case *opensearchapi.CommonMappingByteNumberProperty:
			m[name] = opensearchapi.NewCommonMappingPropertyFromByteNumberProperty(*value)
		case *opensearchapi.CommonMappingShortNumberProperty:
			m[name] = opensearchapi.NewCommonMappingPropertyFromShortNumberProperty(*value)
		case *opensearchapi.CommonMappingIntegerNumberProperty:
			m[name] = opensearchapi.NewCommonMappingPropertyFromIntegerNumberProperty(*value)
		case *opensearchapi.CommonMappingUnsignedLongNumberProperty:
			m[name] = opensearchapi.NewCommonMappingPropertyFromUnsignedLongNumberProperty(*value)
		case *opensearchapi.CommonMappingLongNumberProperty:
			m[name] = opensearchapi.NewCommonMappingPropertyFromLongNumberProperty(*value)
		case *opensearchapi.CommonMappingFloatNumberProperty:
			m[name] = opensearchapi.NewCommonMappingPropertyFromFloatNumberProperty(*value)
		case *opensearchapi.CommonMappingDoubleNumberProperty:
			m[name] = opensearchapi.NewCommonMappingPropertyFromDoubleNumberProperty(*value)
		case *opensearchapi.CommonMappingBooleanProperty:
			m[name] = opensearchapi.NewCommonMappingPropertyFromBooleanProperty(*value)
		case *opensearchapi.CommonMappingBinaryProperty:
			m[name] = opensearchapi.NewCommonMappingPropertyFromBinaryProperty(*value)
		case *opensearchapi.CommonMappingFlatObjectProperty:
			m[name] = opensearchapi.NewCommonMappingPropertyFromFlatObjectProperty(*value)
		case *opensearchapi.CommonMappingObjectProperty:
			m[name] = opensearchapi.NewCommonMappingPropertyFromObjectProperty(*value)
		case *opensearchapi.CommonMappingGeoPointProperty:
			m[name] = opensearchapi.NewCommonMappingPropertyFromGeoPointProperty(*value)
		case *opensearchapi.CommonMappingGeoShapeProperty:
			m[name] = opensearchapi.NewCommonMappingPropertyFromGeoShapeProperty(*value)
		case *opensearchapi.CommonMappingTokenCountProperty:
			m[name] = opensearchapi.NewCommonMappingPropertyFromTokenCountProperty(*value)
		case *opensearchapi.CommonMappingNestedProperty:
			m[name] = opensearchapi.NewCommonMappingPropertyFromNestedProperty(*value)
		case *opensearchapi.CommonMappingKNNVectorProperty:
			m[name] = opensearchapi.NewCommonMappingPropertyFromKNNVectorProperty(*value)
		}
	}
}

// TextMappingOption is a functional option applied to a text mapping.
type TextMappingOption func(*opensearchapi.CommonMappingTextProperty)

// WithTextMappingProperties option sets additional mapping properties (i.e., multi-fields) on a text mapping.
func WithTextMappingProperties(props ...MappingOption) TextMappingOption {
	return func(p *opensearchapi.CommonMappingTextProperty) {
		p.Fields = make(map[string]opensearchapi.CommonMappingProperty)
		for props := range slices.Values(props) {
			props(p.Fields)
		}
	}
}

// WithTextMappingAnalyzer option sets the analyzer to use for the text mapping. Note that the analyzer must be present
// in the analysis settings of the index, otherwise this will cause an error at index time.
func WithTextMappingAnalyzer(analyzer CustomAnalyzer) TextMappingOption {
	return func(p *opensearchapi.CommonMappingTextProperty) {
		p.Analyzer = &analyzer.Name
	}
}

// WithTextMappingCopyTo option will copy the value indexed in the text mapping to the named field.
func WithTextMappingCopyTo(to string) TextMappingOption {
	return func(p *opensearchapi.CommonMappingTextProperty) {
		p.CopyTo = &to
	}
}

// WithTextIndex option enables or indexing on the text field.
func WithTextIndex(value bool) TextMappingOption {
	return func(p *opensearchapi.CommonMappingTextProperty) {
		p.Index = &value
	}
}

type TokenCountMappingOption func(*opensearchapi.CommonMappingTokenCountProperty)

// WithTokenCountMappingAnalyzer option sets the analyzer to use for the text mapping. Note that the analyzer must be present
// in the analysis settings of the index, otherwise this will cause an error at index time.
func WithTokenCountMappingAnalyzer(analyzer CustomAnalyzer) TokenCountMappingOption {
	return func(p *opensearchapi.CommonMappingTokenCountProperty) {
		p.Analyzer = &analyzer.Name
	}
}

// SemanticMappingOption is a functional option applied to a semantic text mapping.
type SemanticMappingOption func(*opensearchapi.CommonMappingSemanticProperty)

// WithSemanticMappingModelID option specifies the model id to use with this semantic property mapping for indexing. If
// the [WithSemanticMappingSearchModelID] option is not specified, this model will also be used for searches.
func WithSemanticMappingModelID(id string) SemanticMappingOption {
	return func(p *opensearchapi.CommonMappingSemanticProperty) {
		p.ModelID = id
	}
}

// WithSemanticMappingSearchModelID option specifies the model id to use with this semantic property mapping for
// searches.
func WithSemanticMappingSearchModelID(id string) SemanticMappingOption {
	return func(p *opensearchapi.CommonMappingSemanticProperty) {
		p.SearchModelID = &id
	}
}

// WithSemanticMappingChunking option enables chunking of long-form text during ingestion.
func WithSemanticMappingChunking(value bool) SemanticMappingOption {
	return func(p *opensearchapi.CommonMappingSemanticProperty) {
		p.Chunking = new(opensearchapi.NewCommonMappingSemanticPropertyChunkingFromBool(value))
	}
}

// WithSemanticMappingSkipExistingEmbedding option determines whether to skip embedding generation for the semantic
// field. When enabled, OpenSearch checks the existing document to see if the semantic field already has an embedding
// and whether both the semantic field’s value and the ID of the ML model used to generate the embedding have not
// changed. If both conditions are true, OpenSearch reuses the existing embedding and skips generation. Default is
// false.
func WithSemanticMappingSkipExistingEmbedding(value bool) SemanticMappingOption {
	return func(p *opensearchapi.CommonMappingSemanticProperty) {
		p.SkipExistingEmbedding = &value
	}
}

// ObjectMappingOption is a functional option applied to an object mapping.
type ObjectMappingOption func(*opensearchapi.CommonMappingObjectProperty)

func WithObjectMappingProperties(props ...MappingOption) ObjectMappingOption {
	return func(p *opensearchapi.CommonMappingObjectProperty) {
		p.Properties = make(map[string]opensearchapi.CommonMappingProperty)
		for props := range slices.Values(props) {
			props(p.Properties)
		}
	}
}

func WithObjectMappingDynamic(value opensearchapi.CommonMappingDynamic) ObjectMappingOption {
	return func(p *opensearchapi.CommonMappingObjectProperty) {
		p.Dynamic = &value
	}
}

// KeywordMappingOption is a functional option to apply to a keyword mapping.
type KeywordMappingOption func(*opensearchapi.CommonMappingKeywordProperty)

// WithKeywordMappingNormalizer option sets a normalizer to use on the keyword mapping.
func WithKeywordMappingNormalizer(normalizer CustomNormalizer) KeywordMappingOption {
	return func(p *opensearchapi.CommonMappingKeywordProperty) {
		p.Normalizer = &normalizer.Name
	}
}

// WithKeywordIgnoreAbove option sets a maximum length for keyword values.
func WithKeywordIgnoreAbove(value int) KeywordMappingOption {
	return func(p *opensearchapi.CommonMappingKeywordProperty) {
		p.IgnoreAbove = &value
	}
}

// WithKeywordDocValues option enables or disabled doc values on the keyword field.
func WithKeywordDocValues(value bool) KeywordMappingOption {
	return func(p *opensearchapi.CommonMappingKeywordProperty) {
		p.DocValues = &value
	}
}

// WithKeywordIndex option enables or indexing on the keyword field.
func WithKeywordIndex(value bool) KeywordMappingOption {
	return func(p *opensearchapi.CommonMappingKeywordProperty) {
		p.Index = &value
	}
}

// NestedMappingOption is a functional option to apply to a nested mapping.
//
// https://docs.opensearch.org/latest/mappings/supported-field-types/nested/
type NestedMappingOption func(*opensearchapi.CommonMappingNestedProperty)

func WithNestedMappingProperties(props ...MappingOption) NestedMappingOption {
	return func(p *opensearchapi.CommonMappingNestedProperty) {
		p.Properties = make(map[string]opensearchapi.CommonMappingProperty)
		for props := range slices.Values(props) {
			props(p.Properties)
		}
	}
}

// KNNVectorMappingOption is a functional option to apply to a KNN vector mapping.
//
// https://docs.opensearch.org/latest/mappings/supported-field-types/knn-vector/
type KNNVectorMappingOption func(*opensearchapi.CommonMappingKNNVectorProperty)

func WithKNNVectorDimensions(dim int) KNNVectorMappingOption {
	return func(p *opensearchapi.CommonMappingKNNVectorProperty) {
		p.Dimension = dim
	}
}

func WithKNNVectorMethod(method *opensearchapi.CommonMappingKNNVectorMethod) KNNVectorMappingOption {
	return func(p *opensearchapi.CommonMappingKNNVectorProperty) {
		p.Method = method
	}
}

type CustomAnalyzer struct {
	Name       string
	Definition opensearchapi.CommonAnalysisAnalyzer
}

type CustomTokenizer struct {
	Name       string
	Definition opensearchapi.CommonAnalysisTokenizer
}

type CustomNormalizer struct {
	Name       string
	Definition opensearchapi.CommonAnalysisNormalizer
}

// UpdateIndexMappings will update existing mappings in the given index.
func UpdateIndexMappings(
	ctx context.Context,
	client opensearchapi.IndicesClient,
	index string,
	mappings opensearchapi.IndicesPutMappingBody,
) error {
	req := opensearchapi.IndicesPutMappingReq{
		Indices: []string{index},
		Body:    &mappings,
		Header:  opensearch.NewRequestHeaders(ctx),
	}
	// Update the mappings.
	if _, err := client.PutMapping(ctx, &req); err != nil {
		return opensearch.HandleError("update mappings", err)
	}
	return nil
}
