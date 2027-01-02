package requestbody_test

import (
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fastygo/server/internal/testutil"

	"github.com/fastygo/server/internal/requestbody"
	"github.com/fastygo/server/pkg/domain"
)

// bodyAccesses returns accesses to .Body fields. Every incoming request body
// must be read through internal/requestbody.
func bodyAccesses(name string, src any) ([]string, error) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, name, src, 0)
	if err != nil {
		return nil, err
	}
	var found []string
	ast.Inspect(f, func(n ast.Node) bool {
		sel, ok := n.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		switch sel.Sel.Name {
		case "Body", "ParseForm", "ParseMultipartForm", "MultipartReader", "FormValue", "PostFormValue", "FormFile":
			found = append(found, fset.Position(sel.Pos()).String()+": "+sel.Sel.Name)
		}
		return true
	})
	return found, nil
}

func TestRequestBodiesUseSharedDecoder(t *testing.T) {
	root := filepath.Join("..", "..")
	// These files access outgoing webhook responses or test recorder responses.
	allowed := map[string]bool{
		"internal/requestbody/requestbody.go": true,
		"internal/tenanttest/tenanttest.go":   true,
		"pkg/outbox/worker.go":                true,
	}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if path != root && (strings.HasPrefix(d.Name(), ".") || d.Name() == "testdata" || d.Name() == "vendor") {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		src, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		checkJSON := strings.HasPrefix(rel, "pkg/httpapi/") || strings.HasPrefix(rel, "pkg/mcp/")
		if checkJSON && (strings.Contains(string(src), "json.NewDecoder(")) {
			t.Errorf("%s: use internal/requestbody instead of json.NewDecoder", rel)
		}
		if allowed[rel] {
			return nil
		}
		found, err := bodyAccesses(rel, src)
		if err != nil {
			return err
		}
		for _, access := range found {
			t.Errorf("%s: read request bodies through internal/requestbody", access)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestRequestBodyLintDetectsRawDecoder(t *testing.T) {
	found, err := bodyAccesses("raw.go", []byte("package p; func f() { json.NewDecoder(r.Body).Decode(&v) }"))
	if err != nil {
		t.Fatal(err)
	}
	if len(found) != 1 {
		t.Fatalf("found %v, want one body access", found)
	}
}

func TestDecodeMalformedBodyWrapsValidation(t *testing.T) {
	for _, body := range []string{"", "{", "{} {}", "{} x"} {
		var v any
		req := httptest.NewRequest("POST", "/", strings.NewReader(body))
		err := requestbody.Decode(testutil.WithDeadlines(httptest.NewRecorder()), req, requestbody.DefaultMaxRequestBytes, &v, false)
		if !errors.Is(err, domain.ErrValidation) {
			t.Errorf("body %q: error %v, want domain.ErrValidation", body, err)
		}
	}
}
