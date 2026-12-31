package sqlite

import (
	"database/sql/driver"
	"strings"
	"sync"

	"modernc.org/sqlite"
)

var registerLower sync.Once

func init() {
	registerUnicodeLower()
}

func registerUnicodeLower() {
	registerLower.Do(func() {
		sqlite.MustRegisterDeterministicScalarFunction("fastygo_lower", 1, func(_ *sqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
			if len(args) == 0 || args[0] == nil {
				return nil, nil
			}
			switch v := args[0].(type) {
			case string:
				return strings.ToLower(v), nil
			case []byte:
				return strings.ToLower(string(v)), nil
			default:
				return nil, nil
			}
		})
	})
}
