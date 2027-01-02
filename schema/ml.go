/*
 * Copyright (c) 2027 Immanent Tech
 * SPDX-License-Identifier: AGPL-3.0-or-later
 */

package schema

import (
	"net/http"

	"github.com/opensearch-project/opensearch-go/v5/opensearchapi"

	"github.com/immanent-tech/foragd/providers/opensearch/ingest"
	"github.com/immanent-tech/foragd/providers/opensearch/ml"
)

const (
	MLConnectorDocID   = "vertexai-doc"
	MLConnectorQueryID = "vertexai-query"
	MLModelDocID       = "vertexai-model-doc"
	MLModelQueryID     = "vertexai-model-query"
)

var (
	KNNVectorConfig = opensearchapi.CommonMappingKNNVectorMethod{
		Engine:    new("faiss"),
		SpaceType: new("cosinesimil"),
		Name:      "hnsw",
	}
	KNNVectorDimensions = 768

	FixedTokenLengthChunking = ingest.CustomTextChunkingFixedTokenLength{
		TokenLimit:    384,
		OverlapRate:   0.1,
		Tokenizer:     new("uax_url_email"),
		MaxChunkLimit: -1,
	}
)

//nolint:dupl
func VertexAIConnectorDoc(projectID, region string, version int) *ml.VertexAIConnector {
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

//nolint:dupl
func VertexAIConnectorQuery(projectID, region string, version int) *ml.VertexAIConnector {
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
