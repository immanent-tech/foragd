/*
 * Copyright (c) 2026 Immanent Tech
 * SPDX-License-Identifier: AGPL-3.0-or-later
 */

package schema

import (
	"bytes"
	"encoding/json"

	"github.com/opensearch-project/opensearch-go/v5/opensearchapi"

	"github.com/immanent-tech/foragd/providers/opensearch/indices"
	"github.com/immanent-tech/foragd/providers/opensearch/ingest"
)

var FeedSourceExcludes = []string{"description_embedding"}

var FeedsMappings = indices.NewMappings(
	IDMapping("feed_id"),
	indices.WithMapping[opensearchapi.CommonMappingDateNanosProperty]("created_at"),
	indices.WithMapping[opensearchapi.CommonMappingDateNanosProperty]("last_fetched"),
	indices.WithMapping[opensearchapi.CommonMappingUnsignedLongNumberProperty]("update_interval"),
	indices.WithMapping[opensearchapi.CommonMappingBooleanProperty]("updates_disabled"),
	indices.WithMapping("source_urls", indices.WithKeywordIgnoreAbove(256)),
	indices.WithMapping("fetch_method", indices.WithKeywordIgnoreAbove(24)),
	indices.WithMapping[opensearchapi.CommonMappingFlatObjectProperty]("fetch_options"),
	indices.WithMapping[opensearchapi.CommonMappingFlatObjectProperty]("quirks"),
	indices.WithMapping("domain",
		indices.WithTextMappingAnalyzer(domainNameAnalyzer),
		indices.WithTextMappingProperties(
			indices.WithMapping("raw", indices.WithKeywordIgnoreAbove(256)),
			indices.WithMapping[opensearchapi.CommonMappingSearchAsYouTypeProperty]("search"),
		),
	),
	indices.WithMapping[opensearchapi.CommonMappingFlatObjectProperty]("source_data"),
	indices.WithMapping("customisation",
		indices.WithObjectMappingDynamic(opensearchapi.NewCommonMappingDynamicFromBool(false)),
		indices.WithObjectMappingProperties(
			indices.WithMapping("title",
				indices.WithTextMappingProperties(
					indices.WithMapping("exact",
						indices.WithTextMappingAnalyzer(englishExactAnalyzer),
					),
					indices.WithMapping[opensearchapi.CommonMappingSearchAsYouTypeProperty]("search"),
				),
			),
		),
	),
	indices.WithMapping("description",
		indices.WithTextMappingAnalyzer(htmlAnalyzer),
	),
	indices.WithMapping("description_embedding",
		indices.WithNestedMappingProperties(
			indices.WithMapping("knn",
				indices.WithKNNVectorDimensions(KNNVectorDimensions),
				indices.WithKNNVectorMethod(&KNNVectorConfig),
			),
		),
	),
)

// FeedsComponentTemplate is a component template containing [FeedMappings].
var FeedsComponentTemplate = indices.NewComponentTemplateRequest(FeedsIndex.String(),
	indices.WithIndexSettings(
		indices.WithMappings(FeedsMappings),
		indices.WithAnalyzer(englishExactAnalyzer),
		indices.WithAnalyzer(domainNameAnalyzer),
		indices.WithTokenizer(domainTokenizer),
		indices.WithAnalyzer(htmlAnalyzer),
		indices.WithTokenizer(emailTokenizer),
		indices.WithDynamicMapping(false),
		indices.WithSourceExclude("description_semantic_info"),
		indices.WithKNN(),
		indices.WithMaxTokenCount(50000),
		indices.WithDefaultPipeline(ItemsIndex.String()+"-pipeline"),
	),
)

// FeedsIndexTemplate is a index template for [models.Feed].
var FeedsIndexTemplate = indices.NewIndexTemplateRequest(FeedsIndex.String(),
	indices.WithComponentTemplates("common", FeedsIndex.String()),
	indices.WithIndexPatterns(FeedsIndex.String()+"-*"),
	indices.WithIndexTemplatePriority(999),
)

// FeedsIngestPipeline defines an ingest pipeline for processing [models.Feed] before indexing.
func FeedsIngestPipeline() opensearchapi.IngestPutPipelineReq {
	body, err := json.Marshal(ingest.CustomIngestPutPipelineBody{
		Description: new("Ingest pipeline for feeds"),
		Processors: []ingest.CustomIngestProcessorContainer{
			{
				TextChunking: &ingest.CustomTextChunkingProcessor{
					FieldMap: map[string]string{
						"description": "description_chunks",
					},
					IgnoreMissing: true,
					Algorithm: ingest.CustomTextChunkingAlgorithm{
						FixedTokenLength: FixedTokenLengthChunking,
					},
				},
			},
			{
				TextEmbedding: &ingest.CustomTextEmbeddingProcessor{
					ModelID: MLModelDocID,
					FieldMap: map[string]string{
						"description_chunks": "description_embedding",
					},
					SkipExisting: true,
				},
			},
		},
	})
	if err != nil {
		panic(err)
	}

	return opensearchapi.IngestPutPipelineReq{
		ID:         FeedsIndex.String() + "-pipeline",
		BodyReader: bytes.NewReader(body),
	}
}
