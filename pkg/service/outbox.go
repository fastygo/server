package service

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/fastygo/server/pkg/domain"
)

// PublishEvent writes an outbox event. Call it inside WithinTx so the event
// commits or rolls back together with the business change.
func (s *CoreService) PublishEvent(ctx context.Context, datasetID, topic, idempotencyKey string, payload any) error {
	if s.jobs == nil {
		return fmt.Errorf("%w: no job queue configured", domain.ErrValidation)
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	return s.jobs.Enqueue(ctx, domain.Job{ID: newID("evt"), DatasetID: datasetID, Topic: topic, Payload: raw, IdempotencyKey: idempotencyKey})
}
