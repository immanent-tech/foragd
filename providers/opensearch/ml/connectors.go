/*
 * Copyright (c) 2026 Immanent Tech
 * SPDX-License-Identifier: AGPL-3.0-or-later
 */

package ml

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"slices"

	"github.com/opensearch-project/opensearch-go/v5/opensearchapi"
	"github.com/opensearch-project/opensearch-go/v5/plugins/ml"
	slogctx "github.com/veqryn/slog-context"

	"github.com/immanent-tech/foragd/providers/opensearch"
)

type OllamaConnector struct {
	ml.MLCreateConnectorBody

	ID         string                    `json:"connector_id"`
	Parameters OllamaConnectorParameters `json:"parameters"`
}

func NewOllamaConnector(id, endpoint, model string, version int) *OllamaConnector {
	return &OllamaConnector{
		ID:          id,
		Name:        "Ollama Connector: embeddings",
		Description: "Ollama text embedding connector",
		Version:     version,
		Protocol:    "http",
		ClientConfig: &opensearchapi.MLClientConfig{
			ConnectionTimeout:  new(300),
			ReadTimeout:        new(300),
			RetryBackoffPolicy: new("exponential_full_jitter"),
			MaxRetryTimes:      new(-1),
		},
		Parameters: OllamaConnectorParameters{
			Endpoint: endpoint,
			Model:    model,
		},
		Actions: []opensearchapi.MLAction{
			{
				ActionType: new("predict"),
				Method:     new(http.MethodPost),
				URL:        new(`http://${parameters.endpoint}/v1/embeddings`),
				RequestBody: new(
					`{ "model": "${parameters.model}", "input": ${parameters.input}, "dimensions": ${parameters.dimensions}, "truncate": false }`,
				),
				PreProcessFunction:  new("connector.pre_process.openai.embedding"),
				PostProcessFunction: new("connector.post_process.openai.embedding"),
			},
		},
	}
}

func (c OllamaConnector) GetID() string {
	return c.ID
}

type OllamaConnectorParameters struct {
	Endpoint   string `json:"endpoint"`
	Model      string `json:"model"`
	Dimensions int    `json:"dimensions"`
}

type VertexAIConnector struct {
	ml.MLCreateConnectorBody

	ID         string                      `json:"connector_id"`
	Parameters VertexAIConnectorParameters `json:"parameters"`
	Protocol   *string                     `json:"protocol"`
}

func (c VertexAIConnector) GetID() string {
	return c.ID
}

type VertexAIConnectorParameters struct {
	ProjectID string `json:"project_id"`
	Location  string `json:"location"`
	Model     string `json:"model"`
	AuthMode  string `json:"auth_mode"`
	Scopes    string `json:"scopes"`
}

type Connector interface {
	GetID() string
}

// ConfigureMLConnectors will either create or update an model connector in the cluster, based on the config read from
// the environment.
func ConfigureMLConnectors(ctx context.Context, client ml.ConnectorClient, connectors ...Connector) error {
	for connector := range slices.Values(connectors) {
		body, err := json.Marshal(connector)
		if err != nil {
			return fmt.Errorf("marshal connector %s: %w", connector.GetID(), err)
		}
		resp, err := client.GetConnector(ctx, ml.GetConnectorReq{ConnectorID: connector.GetID()})
		switch {
		case err == nil && resp.Inspect().Response.StatusCode == http.StatusOK:
			// Create connector.
			req := ml.UpdateConnectorReq{
				ConnectorID: connector.GetID(),
				BodyReader:  bytes.NewReader(body),
				Header:      opensearch.NewRequestHeaders(ctx),
			}
			resp, err := client.UpdateConnector(ctx, req)
			if err != nil {
				if resp != nil {
					return opensearch.HandleError("update connector", resp.Inspect().Response, err)
				} else {
					return opensearch.HandleError("update connector", nil, err)
				}
			}
			slogctx.Info(ctx, "Connector updated.", slog.String("connector_id", connector.GetID()))
		case err != nil && resp.Inspect().Response.StatusCode == http.StatusNotFound:
			// Create connector.
			req := &ml.CreateConnectorReq{
				BodyReader: bytes.NewReader(body),
				Header:     opensearch.NewRequestHeaders(ctx),
			}
			resp, err := client.CreateConnector(ctx, req)
			if err != nil {
				if resp != nil {
					return opensearch.HandleError("create connector", resp.Inspect().Response, err)
				} else {
					return opensearch.HandleError("create connector", nil, err)
				}
			}
			slogctx.Info(ctx, "Connector created.", slog.String("connector_id", connector.GetID()))
		default:
			if resp != nil {
				return opensearch.HandleError("get connector", resp.Inspect().Response, err)
			} else {
				return opensearch.HandleError("get connector", nil, err)
			}
		}
	}
	return nil
}
