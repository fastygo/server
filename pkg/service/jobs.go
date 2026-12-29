package service

import (
	"context"
	"fmt"

	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/ports"
)

func (s *CoreService) leasedQueue(p domain.Principal, datasetID string) (ports.LeasedQueue, error) {
	if err := requireOn(p, datasetID, domain.CapSchemaWrite); err != nil {
		return nil, err
	}
	q, ok := s.jobs.(ports.LeasedQueue)
	if !ok {
		return nil, fmt.Errorf("%w: queue does not support leases", domain.ErrValidation)
	}
	return q, nil
}

// DeadJobs lists dead-lettered jobs of a dataset.
func (s *CoreService) DeadJobs(ctx context.Context, p domain.Principal, datasetID string) ([]domain.Job, error) {
	q, err := s.leasedQueue(p, datasetID)
	if err != nil {
		return nil, err
	}
	all, err := q.DeadLetters(ctx)
	if err != nil {
		return nil, err
	}
	out := []domain.Job{}
	for _, j := range all {
		if j.DatasetID == datasetID {
			out = append(out, j)
		}
	}
	return out, nil
}

// RetryDeadJob returns a dead-lettered job to the queue.
func (s *CoreService) RetryDeadJob(ctx context.Context, p domain.Principal, datasetID, id string) error {
	q, err := s.leasedQueue(p, datasetID)
	if err != nil {
		return err
	}
	return q.Requeue(ctx, datasetID, id)
}
