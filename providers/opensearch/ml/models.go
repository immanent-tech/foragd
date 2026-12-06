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

	"github.com/opensearch-project/opensearch-go/v5/plugins/ml"
	slogctx "github.com/veqryn/slog-context"

	"github.com/immanent-tech/foragd/providers/opensearch"
)

// type Model struct {
// 	ml.MLRegisterModelBody

// 	Protocol *string
// 	ID       *string `json:"model_id,omitempty"`
// }

type Model interface {
	GetID() string
}

// ConfigureModel will register and deploy a model from the given connector.
func (c *Client) ConfigureModel(ctx context.Context, models ...Model) error {
	for model := range slices.Values(models) {
		body, err := json.Marshal(model)
		if err != nil {
			return fmt.Errorf("marshal model %s: %w", model.GetID(), err)
		}
		exists, err := c.modelExists(ctx, model.GetID())
		if err != nil {
			return fmt.Errorf("check model exists: %w", err)
		}
		if exists {
			// Update existing model.
			if _, err := c.Model.UpdateModel(ctx, ml.UpdateModelReq{
				ModelID:    model.GetID(),
				Header:     opensearch.NewRequestHeaders(ctx),
				BodyReader: bytes.NewReader(body),
			}); err != nil {
				return opensearch.HandleError("update model", err)
			}
			slogctx.Info(
				ctx,
				"Model updated.",
				slog.String("model_id", model.GetID()),
			)
		} else {
			// Create model.
			if _, err := c.Model.RegisterModel(ctx, &ml.RegisterModelReq{
				Header:     opensearch.NewRequestHeaders(ctx),
				BodyReader: bytes.NewReader(body),
			}); err != nil {
				return opensearch.HandleError("register model", err)
			}
			slogctx.Info(
				ctx,
				"Model created.",
				slog.String("model_id", model.GetID()),
			)
		}

		if _, err := c.Model.DeployModel(ctx, ml.DeployModelReq{
			Header:  opensearch.NewRequestHeaders(ctx),
			ModelID: model.GetID(),
		}); err != nil {
			return opensearch.HandleError("create index", err)
		}
	}
	return nil
}

func (c *Client) modelExists(ctx context.Context, modelID string) (bool, error) {
	resp, err := c.Model.GetModel(ctx, ml.GetModelReq{
		Header:  opensearch.NewRequestHeaders(ctx),
		ModelID: modelID,
	})
	switch {
	case err == nil && resp.Inspect().Response.StatusCode == http.StatusOK:
		return true, nil
	case err != nil && resp.Inspect().Response.StatusCode == http.StatusNotFound:
		return false, nil
	default:
		return false, opensearch.HandleError("get model", err)
	}
}
