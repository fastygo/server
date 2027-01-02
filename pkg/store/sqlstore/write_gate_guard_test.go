package sqlstore

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/parser"
	"go/printer"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeAccessViolations(name string, src any) ([]string, error) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, name, src, 0)
	if err != nil {
		return nil, err
	}
	render := func(n ast.Node) string {
		var b bytes.Buffer
		_ = printer.Fprint(&b, fset, n)
		return b.String()
	}
	var violations []string
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Body == nil {
			ast.Inspect(decl, func(n ast.Node) bool {
				if sel, ok := n.(*ast.SelectorExpr); ok && isSQLWrite(sel.Sel.Name) && strings.HasPrefix(name, "pkg/store/") {
					violations = append(violations, fmt.Sprintf("%s: package-level %s", fset.Position(sel.Pos()), sel.Sel.Name))
				}
				return true
			})
			continue
		}
		where := name + ":" + fn.Name.Name
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			sel, ok := n.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			method := sel.Sel.Name
			receiver := render(sel.X)
			bad := func() {
				violations = append(violations, fmt.Sprintf("%s: %s.%s must use the gated write helpers", fset.Position(sel.Pos()), receiver, method))
			}

			if method == "Enter" && strings.Contains(receiver, "writeGate") && where != "pkg/store/sqlstore/write_gate.go:withWrite" {
				bad()
			}
			if method == "runWriteTx" || method == "migrationExec" || method == "migrationTx" {
				switch method {
				case "runWriteTx":
					if where != "pkg/store/sqlstore/write_gate.go:writeTx" && where != "pkg/store/sqlstore/write_gate.go:migrationTx" {
						bad()
					}
				case "migrationTx":
					if where != "pkg/store/sqlstore/index_upgrade.go:upgradeEmptyIndexes" {
						bad()
					}
				case "migrationExec":
					if !migrationFunctions[fn.Name.Name] || !strings.HasPrefix(name, "pkg/store/sqlstore/") {
						bad()
					}
				}
			}

			if !isSQLWrite(method) {
				return true
			}
			inStorage := strings.HasPrefix(name, "pkg/store/sqlstore/") ||
				strings.HasPrefix(name, "pkg/store/sqlite/") ||
				strings.HasPrefix(name, "pkg/store/postgres/")
			switch where {
			case "pkg/store/sqlstore/write_gate.go:runWriteTx":
				if method == "BeginTx" && receiver == "s.db" {
					return true
				}
			case "pkg/store/sqlstore/write_gate.go:writeExec",
				"pkg/store/sqlstore/write_gate.go:migrationExec",
				"pkg/store/sqlstore/write_gate.go:ExecContext":
				if method == "ExecContext" {
					return true
				}
			case "pkg/store/sqlstore/store.go:ExportSnapshot":
				if method == "BeginTx" && receiver == "s.db" {
					return true
				}
			case "pkg/store/sqlite/sqlite.go:open":
				if method == "ExecContext" && receiver == "db" {
					return true
				}
			}
			if !inStorage {
				// Other packages must not write directly through a SQL database.
				if strings.HasPrefix(name, "pkg/store/storetest/") {
					return true
				}
				if method == "ExecContext" || method == "BeginTx" || method == "PrepareContext" {
					bad()
				}
				return true
			}
			if method == "ExecContext" {
				// s.conn returns a guarded connection whenever a gate is configured.
				if receiver == "s.conn(ctx)" || receiver == "s.conn(txCtx)" {
					return true
				}
				if receiver == "ex" && usesGuardedExec(fn) {
					return true
				}
				if receiver == "tx" && where == "pkg/store/sqlstore/lock.go:lockWriters" {
					return true
				}
			}
			bad()
			return true
		})
	}
	return violations, nil
}

func isSQLWrite(name string) bool {
	switch name {
	case "Exec", "ExecContext", "Begin", "BeginTx", "Conn", "Prepare", "PrepareContext":
		return true
	}
	return false
}

var migrationFunctions = map[string]bool{
	"migrate": true, "upgradeSchema": true, "execAll": true,
	"upgradeTombstones": true, "upgradeTombstoneData": true,
	"addColumn": true, "upgradeTenantIDs": true,
}

// usesGuardedExec reports whether ex comes only from s.conn or from a parameter
// of an internal helper that receives such a connection.
func usesGuardedExec(fn *ast.FuncDecl) bool {
	fset := token.NewFileSet()
	render := func(n ast.Node) string {
		var b bytes.Buffer
		_ = printer.Fprint(&b, fset, n)
		return b.String()
	}
	found := false
	valid := true
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.AssignStmt:
			for i, lhs := range x.Lhs {
				if id, ok := lhs.(*ast.Ident); ok && id.Name == "ex" {
					found = true
					if i >= len(x.Rhs) {
						valid = false
						continue
					}
					rhs := render(x.Rhs[i])
					if rhs != "s.conn(ctx)" && rhs != "s.conn(txCtx)" {
						valid = false
					}
				}
			}
		case *ast.ValueSpec:
			for i, id := range x.Names {
				if id.Name == "ex" {
					found = true
					if i >= len(x.Values) || (render(x.Values[i]) != "s.conn(ctx)" && render(x.Values[i]) != "s.conn(txCtx)") {
						valid = false
					}
				}
			}
		}
		return true
	})
	for _, p := range fn.Type.Params.List {
		for _, id := range p.Names {
			if id.Name == "ex" && render(p.Type) == "sqlExecer" {
				found = true
			}
		}
	}
	return found && valid
}

func TestSQLWritesUseWriteGate(t *testing.T) {
	root := filepath.Join("..", "..", "..")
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
		v, err := writeAccessViolations(rel, src)
		if err != nil {
			return err
		}
		for _, msg := range v {
			t.Error(msg)
		}
		if strings.HasPrefix(rel, "pkg/store/") && !strings.HasPrefix(rel, "pkg/store/storetest/") &&
			strings.Contains(strings.ToUpper(string(src)), "RETURNING ") && rel != "pkg/store/sqlstore/queue.go" {
			t.Errorf("%s: query-based write must be reviewed and gated", rel)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestSQLWriteGuardDetectsBypass(t *testing.T) {
	for _, body := range []string{
		"s.db.ExecContext(ctx, query)",
		"s.db.BeginTx(ctx, nil)",
		"s.db.Begin()",
		"s.db.PrepareContext(ctx, query)",
		"s.db.Conn(ctx)",
		"ex := s.db; ex.ExecContext(ctx, query)",
	} {
		src := "package sqlstore; func (s *Store) bypass() { " + body + " }"
		v, err := writeAccessViolations("pkg/store/sqlstore/new.go", src)
		if err != nil {
			t.Fatal(err)
		}
		if len(v) == 0 {
			t.Errorf("guard did not detect %s", body)
		}
	}
}
