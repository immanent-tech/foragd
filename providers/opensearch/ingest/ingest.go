/*
 * Copyright (c) 2026 Immanent Tech
 * SPDX-License-Identifier: AGPL-3.0-or-later
 */

package ingest

import (
	"context"

	"github.com/opensearch-project/opensearch-go/v5/opensearchapi"

	"github.com/immanent-tech/foragd/providers/opensearch"
)

type CustomIngestProcessorContainer struct {
	opensearchapi.IngestProcessorContainer

	TextEmbedding *CustomTextEmbeddingProcessor `json:"text_embedding,omitempty"`
	TextChunking  *CustomTextChunkingProcessor  `json:"text_chunking,omitempty"`
}

type CustomTextEmbeddingProcessor struct {
	opensearchapi.IngestTextEmbeddingProcessor

	SkipExisting bool `json:"skip_existing"`
}

type CustomTextChunkingProcessor struct {
	FieldMap  map[string]string           `json:"field_map"`
	Algorithm CustomTextChunkingAlgorithm `json:"algorithm"`
}

type CustomTextChunkingAlgorithm struct {
	FixedTokenLength CustomTextChunkingFixedTokenLength `json:"fixed_token_length"`
}

type CustomTextChunkingFixedTokenLength struct {
	TokenLimit  int     `json:"token_limit"`
	OverlapRate float64 `json:"overlap_rate"`
}

type CustomIngestPutPipelineBody struct {
	opensearchapi.IngestPutPipelineBody

	Processors []CustomIngestProcessorContainer `json:"processors"`
}

// NewIngestPipeline configures an ingest pipeline in the cluster.
func NewIngestPipeline(
	ctx context.Context,
	client *opensearchapi.IngestClient,
	req opensearchapi.IngestPutPipelineReq,
) error {
	if req.Header == nil {
		req.Header = opensearch.NewRequestHeaders(ctx)
	}
	resp, err := client.PutPipeline(ctx, req)
	if err != nil {
		if resp != nil {
			return opensearch.HandleError("put ingest pipeline", resp.Inspect().Response, err)
		} else {
			return opensearch.HandleError("put ingest pipeline", nil, err)
		}
	}
	return nil
}
