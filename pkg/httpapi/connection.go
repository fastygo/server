package httpapi

import (
	"context"
	"net"

	"github.com/fastygo/server/internal/requestbody"
)

// ConnContext records the connection for use by the fallback request body
// deadline when a ResponseWriter does not support read deadlines. Set it as
// http.Server.ConnContext. Preferred hosts still implement Unwrap on every
// ResponseWriter wrapper so that progress-based deadlines work directly.
func ConnContext(ctx context.Context, c net.Conn) context.Context {
	return requestbody.ConnContext(ctx, c)
}
