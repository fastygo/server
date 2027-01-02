package requestbody

import "sync"

func ResetUnsupportedLog() { unsupportedOnce = sync.Once{} }
