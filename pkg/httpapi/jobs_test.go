package httpapi_test

import (
	"context"
	"strings"
	"testing"

	"github.com/fastygo/server/internal/testutil"
	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/httpapi"
	"github.com/fastygo/server/pkg/service"
	"github.com/fastygo/server/pkg/store/memory"
)

func TestDeadJobEndpoints(t *testing.T) {
	st := memory.NewStore()
	svc := service.NewCoreService(st, st, st, st, st)
	_ = st.Enqueue(context.Background(), domain.Job{ID: "j1", DatasetID: "a", Topic: "t", Dead: true})
	_ = st.Enqueue(context.Background(), domain.Job{ID: "j2", DatasetID: "b", Topic: "t", Dead: true})
	h := testutil.Must(httpapi.NewHandler(svc, httpapi.Config{BearerToken: "r", BearerGrants: []domain.Grant{{Dataset: "a", Role: domain.RoleRead}},
		Credentials: []httpapi.Credential{{Token: "adm", ID: "adm", Grants: []domain.Grant{{Dataset: "a", Role: domain.RoleAdmin}}}}}))
	got := call(h, "GET", "/api/v1/datasets/a/jobs/dead", "adm", "")
	if got.Code != 200 || !strings.Contains(got.Body.String(), "j1") || strings.Contains(got.Body.String(), "j2") {
		t.Fatalf("list: %s", got.Body)
	}
	if got := call(h, "GET", "/api/v1/datasets/a/jobs/dead", "r", ""); got.Code != 403 {
		t.Fatalf("reader: %d", got.Code)
	}
	if got := call(h, "POST", "/api/v1/datasets/a/jobs/dead/j1/retry", "adm", ""); got.Code != 200 {
		t.Fatalf("retry: %d", got.Code)
	}
	if got := call(h, "POST", "/api/v1/datasets/a/jobs/dead/j1/retry", "adm", ""); got.Code != 404 {
		t.Fatalf("retry again: %d", got.Code)
	}
	if got := call(h, "POST", "/api/v1/datasets/b/jobs/dead/j2/retry", "adm", ""); got.Code != 403 {
		t.Fatalf("other dataset: %d", got.Code)
	}
}
