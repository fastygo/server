package memory

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"slices"
	"time"

	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/ports"
)

var _ ports.LeasedQueue = (*Store)(nil)

type queuedJob struct {
	domain.Job
	availableAt time.Time
}

func (s *Store) Claim(ctx context.Context, opts ports.ClaimOptions) (domain.Job, bool, error) {
	release := s.enter(ctx)
	defer release()
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.jobs {
		j := &s.jobs[i]
		if j.Dead || j.availableAt.After(opts.Now) {
			continue
		}
		if opts.MaxAttempts > 0 && j.Attempts >= opts.MaxAttempts {
			j.Dead, j.LeaseToken, j.LastError = true, "", "lease expired"
			continue
		}
		if len(opts.Topics) > 0 && !slices.Contains(opts.Topics, j.Topic) {
			continue
		}
		var raw [16]byte
		_, _ = rand.Read(raw[:])
		j.LeaseToken = hex.EncodeToString(raw[:])
		j.Attempts++
		j.availableAt = opts.Now.Add(opts.Lease)
		return j.Job, true, nil
	}
	return domain.Job{}, false, nil
}

func (s *Store) leased(job domain.Job) (int, error) {
	if job.LeaseToken != "" {
		for i := range s.jobs {
			if s.jobs[i].LeaseToken == job.LeaseToken {
				return i, nil
			}
		}
	}
	return 0, fmt.Errorf("%w: lease for job %q was lost", domain.ErrVersionConflict, job.ID)
}

func (s *Store) Ack(ctx context.Context, job domain.Job) error {
	release := s.enter(ctx)
	defer release()
	s.mu.Lock()
	defer s.mu.Unlock()
	i, err := s.leased(job)
	if err != nil {
		return err
	}
	s.jobs = slices.Delete(s.jobs, i, i+1)
	return nil
}

func (s *Store) Retry(ctx context.Context, job domain.Job, opts ports.RetryOptions) (bool, error) {
	release := s.enter(ctx)
	defer release()
	s.mu.Lock()
	defer s.mu.Unlock()
	i, err := s.leased(job)
	if err != nil {
		return false, err
	}
	j := &s.jobs[i]
	j.Dead = opts.MaxAttempts > 0 && j.Attempts >= opts.MaxAttempts
	j.LeaseToken, j.LastError, j.availableAt = "", opts.Error, opts.Now.Add(opts.Delay)
	return j.Dead, nil
}

func (s *Store) DeadLetters(ctx context.Context) ([]domain.Job, error) {
	release := s.enter(ctx)
	defer release()
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := []domain.Job{}
	for _, j := range s.jobs {
		if j.Dead {
			out = append(out, j.Job)
		}
	}
	return out, nil
}

func (s *Store) Requeue(ctx context.Context, datasetID, id string) error {
	release := s.enter(ctx)
	defer release()
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.jobs {
		j := &s.jobs[i]
		if j.Dead && j.DatasetID == datasetID && j.ID == id {
			j.Dead, j.Attempts, j.availableAt = false, 0, time.Time{}
			return nil
		}
	}
	return fmt.Errorf("%w: dead job %q", domain.ErrNotFound, id)
}
