package sqlstore_test

import (
	"context"
	"testing"
	"time"

	"github.com/fastygo/server/pkg/ports"
	"github.com/fastygo/server/pkg/store/sqlite"
)

func TestClaimAdoptsLegacyJobs(t *testing.T) {
	ctx := context.Background()
	st, err := sqlite.Open(ctx, ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if _, err := st.DB().Exec("INSERT INTO fastygo_jobs (id, dataset_id, topic, payload_json, created_at) VALUES ('old', 'd', 't', '{}', '')"); err != nil {
		t.Fatal(err)
	}
	jobs, err := st.ListJobs(ctx)
	if err != nil || len(jobs) != 1 {
		t.Fatalf("list: %v %v", jobs, err)
	}
	job, ok, err := st.Claim(ctx, ports.ClaimOptions{Now: time.Now(), Lease: time.Minute})
	if err != nil || !ok || job.ID != "old" {
		t.Fatalf("claim: %+v %v", job, err)
	}
	if err := st.Ack(ctx, job); err != nil {
		t.Fatal(err)
	}
}
