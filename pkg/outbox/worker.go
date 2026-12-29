package outbox

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/fastygo/server/pkg/domain"
)

// Worker runs a Dispatcher continuously with a fixed number of goroutines.
type Worker struct {
	Dispatcher  *Dispatcher
	Concurrency int
	Poll        time.Duration
	OnError     func(error)
}

// Run blocks until ctx is cancelled and in-flight jobs finish.
func (w Worker) Run(ctx context.Context) {
	n := max(w.Concurrency, 1)
	poll := w.Poll
	if poll <= 0 {
		poll = time.Second
	}
	var wg sync.WaitGroup
	for range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for ctx.Err() == nil {
				// In-flight jobs finish during shutdown; the lease bounds their runtime.
				ok, err := w.Dispatcher.DispatchOne(context.WithoutCancel(ctx))
				if err != nil && ctx.Err() == nil && w.OnError != nil {
					w.OnError(err)
				}
				if ok && err == nil {
					continue
				}
				select {
				case <-ctx.Done():
				case <-time.After(poll):
				}
			}
		}()
	}
	wg.Wait()
}

// Webhook delivers jobs as signed JSON POST requests.
// The Idempotency-Key header lets receivers drop duplicates.
func Webhook(client *http.Client, url string, secret []byte) Handler {
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	return func(ctx context.Context, job domain.Job) error {
		body, err := json.Marshal(job)
		if err != nil {
			return err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
		if err != nil {
			return err
		}
		key := job.IdempotencyKey
		if key == "" {
			key = job.ID
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Idempotency-Key", job.DatasetID+":"+key)
		if len(secret) > 0 {
			mac := hmac.New(sha256.New, secret)
			mac.Write(body)
			req.Header.Set("X-Fastygo-Signature", "sha256="+hex.EncodeToString(mac.Sum(nil)))
		}
		resp, err := client.Do(req)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		if resp.StatusCode < 200 || resp.StatusCode > 299 {
			return fmt.Errorf("webhook returned status %d", resp.StatusCode)
		}
		return nil
	}
}
