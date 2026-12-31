/*
 * Copyright (c) 2026 Immanent Tech
 * SPDX-License-Identifier: AGPL-3.0-or-later
 */

package schema

import (
	"bytes"
	"encoding/json"
	"net/http"

	"github.com/opensearch-project/opensearch-go/v5/opensearchapi"

	"github.com/immanent-tech/foragd/providers/opensearch/indices"
	"github.com/immanent-tech/foragd/providers/opensearch/ingest"
	"github.com/immanent-tech/foragd/providers/opensearch/ml"
)

// ItemsMappings defines the field mappings for [models.Item] indices.
var ItemsMappings = indices.NewMappings(
	indices.WithMapping[opensearchapi.CommonMappingDateNanosProperty]("@timestamp"),
	indices.WithMapping[opensearchapi.CommonMappingDateNanosProperty]("created"),
	IDMapping("feed_id"),
	IDMapping("item_id"),
	indices.WithMapping("feed_title",
		indices.WithTextMappingProperties(
			indices.WithMapping("exact",
				indices.WithTextMappingAnalyzer(englishExactAnalyzer),
			),
			indices.WithMapping[opensearchapi.CommonMappingSearchAsYouTypeProperty]("search"),
		),
	),
	indices.WithMapping("content",
		indices.WithTextMappingCopyTo("content_token_count"),
		indices.WithTextMappingAnalyzer(htmlAnalyzer),
	),
	indices.WithMapping("content_token_count",
		indices.WithTokenCountMappingAnalyzer(htmlAnalyzer),
	),
	indices.WithMapping("content_embedding",
		indices.WithNestedMappingProperties(
			indices.WithMapping("knn",
				indices.WithKNNVectorDimensions(KNNVectorDimensions),
				indices.WithKNNVectorMethod(&KNNVectorConfig),
			),
		),
	),
	indices.WithMapping("description",
		indices.WithTextMappingCopyTo("description_token_count"),
		indices.WithTextMappingAnalyzer(htmlAnalyzer),
	),
	indices.WithMapping("description_token_count",
		indices.WithTokenCountMappingAnalyzer(htmlAnalyzer),
	),
	indices.WithMapping("description_embedding",
		indices.WithNestedMappingProperties(
			indices.WithMapping("knn",
				indices.WithKNNVectorDimensions(KNNVectorDimensions),
				indices.WithKNNVectorMethod(&KNNVectorConfig),
			),
		),
	),
	indices.WithMapping("extension_type", indices.WithKeywordIgnoreAbove(256)),
	indices.WithMapping[opensearchapi.CommonMappingFlatObjectProperty]("extension_data"),
	indices.WithMapping("geo",
		indices.WithObjectMappingDynamic(opensearchapi.NewCommonMappingDynamicFromBool(false)),
		indices.WithObjectMappingProperties(
			indices.WithMapping[opensearchapi.CommonMappingGeoPointProperty]("point"),
		),
	),
	indices.WithMapping("comments_url", indices.WithKeywordIgnoreAbove(256)),
	indices.WithMapping("comments_rss", indices.WithKeywordIgnoreAbove(256)),
)

// ItemsComponentTemplate is a component template containing [ItemMappings].
var ItemsComponentTemplate = func(readAlias string) opensearchapi.ClusterPutComponentTemplateReq {
	return indices.NewComponentTemplateRequest(ItemsIndex.String(),
		indices.WithIndexSettings(
			indices.WithMappings(ItemsMappings),
			indices.WithAnalyzer(englishExactAnalyzer),
			indices.WithAnalyzer(htmlAnalyzer),
			indices.WithTokenizer(emailTokenizer),
			indices.WithReplicas("2"),
			indices.WithKNN(),
			indices.WithMaxTokenCount(50000),
			indices.WithDefaultPipeline(ItemsIndex.String()+"-pipeline"),
			indices.WithAlias(readAlias, nil),
			indices.WithDynamicMapping(false),
			indices.WithSourceExclude("content_token_count"),
			indices.WithSourceExclude("description_token_count"),
		),
	)
}

// ItemsIndexTemplate is a index template for [models.Item].
var ItemsIndexTemplate = indices.NewIndexTemplateRequest(ItemsIndex.String(),
	indices.WithComponentTemplates("common", ItemsIndex.String()),
	indices.WithIndexPatterns(ItemsIndex.String()+"-*"),
	indices.WithIndexTemplatePriority(999),
)

// ItemsIngestPipeline defines an ingest pipeline for processing [models.Item] before indexing.
func ItemsIngestPipeline() opensearchapi.IngestPutPipelineReq {
	body, err := json.Marshal(ingest.CustomIngestPutPipelineBody{
		Description: new("Ingest pipeline for feed items"),
		Processors: []ingest.CustomIngestProcessorContainer{
			{
				TextChunking: &ingest.CustomTextChunkingProcessor{
					FieldMap: map[string]string{
						"content":     "content_chunks",
						"description": "description_chunks",
					},
					IgnoreMissing: true,
					Algorithm: ingest.CustomTextChunkingAlgorithm{
						FixedTokenLength: ingest.CustomTextChunkingFixedTokenLength{
							TokenLimit:    384,
							OverlapRate:   0.1,
							Tokenizer:     new("uax_url_email"),
							MaxChunkLimit: -1,
						},
					},
				},
			},
			{
				TextEmbedding: &ingest.CustomTextEmbeddingProcessor{
					ModelID: MLModelDocID,
					FieldMap: map[string]string{
						"content_chunks":     "content_embedding",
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
		ID:         ItemsIndex.String() + "-pipeline",
		BodyReader: bytes.NewReader(body),
	}
}

// ItemsISMIndexTemplate is an index template to define the rollover alias required for the associated items [ItemsISM]
// ISM policy.
var ItemsISMIndexTemplate = func(writeAlias string) opensearchapi.IndicesPutIndexTemplateReq {
	type body struct {
		IndexPatterns []string `json:"index_patterns"`
		Template      struct {
			Settings struct {
				Plugins struct {
					IndexStateManagement struct {
						RolloverAlias string `json:"rollover_alias"`
					} `json:"index_state_management"`
				} `json:"plugins"`
			} `json:"settings"`
		} `json:"template"`
		Prority int `json:"priority"`
	}

	var settings body
	settings.IndexPatterns = []string{ItemsIndex.String() + "-*"}
	settings.Template.Settings.Plugins.IndexStateManagement.RolloverAlias = writeAlias
	settings.Prority = 998

	data, _ := json.Marshal(&settings)
	return opensearchapi.IndicesPutIndexTemplateReq{
		Name:       ItemsIndex.String() + "-ism",
		BodyReader: bytes.NewReader(data),
	}
}

// ItemsISM is an Index State Management policy to maintain reasonable sizing and history of items indices.
var ItemsISM = opensearchapi.ISMPolicy{
	PolicyID:     new(ItemsIndex.String() + "-ism-policy"),
	Description:  new("ISM Policy to maintain reasonable sizing and history of items indices"),
	DefaultState: new("hot"),
	ISMTemplate: new(opensearchapi.NewISMPolicyTemplateFromISMTemplate(
		opensearchapi.ISMTemplate{
			IndexPatterns: []string{ItemsIndex.String() + "-*"},
			Priority:      new(100.0),
		},
	)),
	States: []opensearchapi.ISMStates{
		{
			Name: new("hot"),
			Actions: []opensearchapi.ISMAction{
				{Rollover: &opensearchapi.ISMActionRollover{MinSize: new("10gb")}},
			},
			Transitions: []opensearchapi.ISMTransition{
				{StateName: new("merge")},
			},
		},
		{
			Name: new("merge"),
			Actions: []opensearchapi.ISMAction{
				{ForceMerge: &opensearchapi.ISMActionForceMerge{MaxNumSegments: new(1)}},
			},
			Transitions: []opensearchapi.ISMTransition{
				{
					StateName:  new("delete"),
					Conditions: map[string]json.RawMessage{"min_index_age": json.RawMessage(`"365d"`)},
				},
			},
		},
		{
			Name: new("delete"),
			Actions: []opensearchapi.ISMAction{
				{Delete: &opensearchapi.ISMActionDelete{}},
			},
		},
	},
}

const (
	MLConnectorDocID   = "vertexai-doc"
	MLConnectorQueryID = "vertexai-query"
	MLModelDocID       = "vertexai-model-doc"
	MLModelQueryID     = "vertexai-model-query"
)

func ItemsVertexAIConnectorDoc(projectID, region string, version int) *ml.VertexAIConnector {
	return &ml.VertexAIConnector{
		ID:          MLConnectorDocID,
		Name:        "Vertex AI embeddings (documents)",
		Description: "text-embedding-004 via google_cloud protocol, ADC auth, task_type RETRIEVAL_DOCUMENT",
		Version:     version,
		Protocol:    new("google_cloud"),
		Parameters: ml.VertexAIConnectorParameters{
			ProjectID: projectID,
			Location:  region,
			Model:     "text-embedding-004",
			AuthMode:  "adc",
			Scopes:    "https://www.googleapis.com/auth/cloud-platform",
		},
		ClientConfig: &opensearchapi.MLClientConfig{
			MaxConnection:       new(30),
			ReadTimeout:         new(60),
			MaxRetryTimes:       new(5),
			RetryBackoffPolicy:  new("exponential_full_jitter"),
			RetryBackoffMillis:  new(500),
			RetryTimeoutSeconds: new(60),
		},
		Credential: opensearchapi.MLCredential{},
		Actions: []opensearchapi.MLAction{
			{
				ActionType: new("predict"),
				Method:     new(http.MethodPost),
				URL: new(
					"https://${parameters.location}-aiplatform.googleapis.com/v1/projects/${parameters.project_id}/locations/${parameters.location}/publishers/google/models/${parameters.model}:predict",
				),
				Headers: &opensearchapi.MLHeaders{
					ContentType: new("application/json"),
				},
				RequestBody: new(`{\"instances\": ${parameters.instances}}`),
				PreProcessFunction: new(
					`String nl = Character.toString((char)10);\nString cr = Character.toString((char)13);\nString tab = Character.toString((char)9);\nStringBuilder sb = new StringBuilder(\"[\");\nfor (int i = 0; i < params.text_docs.size(); i++) {\n  if (i > 0) { sb.append(\",\"); }\n  String t = params.text_docs[i]\n    .replace(\"\\\\\", \"\\\\\\\\\")\n    .replace(\"\\\"\", \"\\\\\\\"\")\n    .replace(nl, \"\\\\n\")\n    .replace(cr, \"\\\\r\")\n    .replace(tab, \"\\\\t\");\n  sb.append(\"{\\\"content\\\":\\\"\").append(t)\n    .append(\"\\\",\\\"task_type\\\":\\\"RETRIEVAL_DOCUMENT\\\"}\");\n}\nsb.append(\"]\");\nreturn \"{\\\"parameters\\\":{\\\"instances\\\":\" + sb.toString() + \"}}\";\n`,
				),
				PostProcessFunction: new(
					`StringBuilder out = new StringBuilder(\"[\");\nfor (int i = 0; i < params.predictions.size(); i++) {\n  def values = params.predictions.get(i)['embeddings']['values'];\n  if (i > 0) { out.append(\",\"); }\n  out.append(\"{\\\"name\\\":\\\"sentence_embedding\\\",\\\"data_type\\\":\\\"FLOAT32\\\",\\\"shape\\\":[\").append(values.size()).append(\"],\\\"data\\\":\").append(values).append(\"}\");\n}\nout.append(\"]\");\nreturn out.toString();`,
				),
			},
		},
	}
}

func ItemsVertexAIConnectorQuery(projectID, region string, version int) *ml.VertexAIConnector {
	return &ml.VertexAIConnector{
		ID:          MLConnectorQueryID,
		Name:        "Vertex AI embeddings (queries)",
		Description: "text-embedding-004 via google_cloud protocol, ADC auth, task_type RETRIEVAL_QUERY",
		Version:     version,
		Protocol:    new("google_cloud"),
		Parameters: ml.VertexAIConnectorParameters{
			ProjectID: projectID,
			Location:  region,
			Model:     "text-embedding-004",
			AuthMode:  "adc",
			Scopes:    "https://www.googleapis.com/auth/cloud-platform",
		},
		ClientConfig: &opensearchapi.MLClientConfig{
			MaxConnection:       new(30),
			ReadTimeout:         new(60),
			MaxRetryTimes:       new(5),
			RetryBackoffPolicy:  new("exponential_full_jitter"),
			RetryBackoffMillis:  new(500),
			RetryTimeoutSeconds: new(60),
		},
		Credential: opensearchapi.MLCredential{},
		Actions: []opensearchapi.MLAction{
			{
				ActionType: new("predict"),
				Method:     new(http.MethodPost),
				URL: new(
					"https://${parameters.location}-aiplatform.googleapis.com/v1/projects/${parameters.project_id}/locations/${parameters.location}/publishers/google/models/${parameters.model}:predict",
				),
				Headers: &opensearchapi.MLHeaders{
					ContentType: new("application/json"),
				},
				RequestBody: new(`{\"instances\": ${parameters.instances}}`),
				PreProcessFunction: new(
					`String nl = Character.toString((char)10);\nString cr = Character.toString((char)13);\nString tab = Character.toString((char)9);\nStringBuilder sb = new StringBuilder(\"[\");\nfor (int i = 0; i < params.text_docs.size(); i++) {\n  if (i > 0) { sb.append(\",\"); }\n  String t = params.text_docs[i]\n    .replace(\"\\\\\", \"\\\\\\\\\")\n    .replace(\"\\\"\", \"\\\\\\\"\")\n    .replace(nl, \"\\\\n\")\n    .replace(cr, \"\\\\r\")\n    .replace(tab, \"\\\\t\");\n  sb.append(\"{\\\"content\\\":\\\"\").append(t)\n    .append(\"\\\",\\\"task_type\\\":\\\"RETRIEVAL_QUERY\\\"}\");\n}\nsb.append(\"]\");\nreturn \"{\\\"parameters\\\":{\\\"instances\\\":\" + sb.toString() + \"}}\";\n`,
				),
				PostProcessFunction: new(
					`StringBuilder out = new StringBuilder(\"[\");\nfor (int i = 0; i < params.predictions.size(); i++) {\n  def values = params.predictions.get(i)['embeddings']['values'];\n  if (i > 0) { out.append(\",\"); }\n  out.append(\"{\\\"name\\\":\\\"sentence_embedding\\\",\\\"data_type\\\":\\\"FLOAT32\\\",\\\"shape\\\":[\").append(values.size()).append(\"],\\\"data\\\":\").append(values).append(\"}\");\n}\nout.append(\"]\");\nreturn out.toString();`,
				),
			},
		},
	}
}
