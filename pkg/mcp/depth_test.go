package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/fastygo/server/internal/testutil"
	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/service"
	"github.com/fastygo/server/pkg/store/memory"
)

func mcpNested(kind string, depth int) string {
	var open, close strings.Builder
	var ends []string
	for i := 0; i < depth; i++ {
		if kind == "objects" || kind == "mixed" && i%2 == 1 {
			open.WriteString("{\"a\":")
			ends = append(ends, "}")
		} else {
			open.WriteString("[")
			ends = append(ends, "]")
		}
	}
	for i := len(ends) - 1; i >= 0; i-- {
		close.WriteString(ends[i])
	}
	return open.String() + "0" + close.String()
}

func TestMCPDepthLimit(t *testing.T) {
	st := memory.NewStore()
	h := testutil.Must(NewHandler(service.NewCoreService(st, st, st, st, st), nil))
	for _, kind := range []string{"arrays", "objects", "mixed"} {
		for _, total := range []int{domain.MaxNestingDepth, domain.MaxNestingDepth + 1} {
			body := "{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"tools/list\",\"params\":" + mcpNested(kind, total-1) + "}"
			rec := httptest.NewRecorder()
			h.ServeHTTP(testutil.WithDeadlines(rec), httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(body)))
			var resp rpcResponse
			if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
				t.Fatal(err)
			}
			if total <= domain.MaxNestingDepth {
				if resp.Error != nil {
					t.Errorf("%s depth %d: %+v", kind, total, resp.Error)
				}
			} else if resp.Error == nil || resp.Error.Code != -32602 || !strings.Contains(resp.Error.Message, domain.ErrValidation.Error()) {
				t.Errorf("%s depth %d: unexpected response %s", kind, total, rec.Body.String())
			}
		}

		req := rpcRequest{Method: "tools/list", Params: json.RawMessage(mcpNested(kind, domain.MaxNestingDepth+1))}
		_, err := h.dispatch(context.Background(), domain.DefaultAgentPrincipal("test"), req)
		if err == nil || !errors.Is(err.cause, domain.ErrValidation) {
			t.Errorf("%s direct params: %+v", kind, err)
		}
	}

	_, err := h.dispatch(context.Background(), domain.DefaultAgentPrincipal("test"), rpcRequest{
		Method: "tools/call",
		Params: json.RawMessage("{\"name\":\"records.list\",\"arguments\":{\"datasetId\":\"a\",\"collection\":\"items\",\"filters\":[" +
			strings.Repeat("{\"op\":\"not\",\"child\":", domain.MaxFilterDepth+1) +
			"{\"field\":\"k\",\"value\":\"v\"}" + strings.Repeat("}", domain.MaxFilterDepth+1) + "]}}"),
	})
	if err == nil || err.Code != -32602 {
		t.Errorf("deep MCP filter: %+v", err)
	}
}
