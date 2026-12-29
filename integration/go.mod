module github.com/fastygo/server/integration

go 1.26.0

require (
	github.com/fastygo/cms v0.0.0
	github.com/fastygo/crm v0.0.0
	github.com/fastygo/server v0.0.0
)

replace github.com/fastygo/server => ../

replace github.com/fastygo/cms => ../../cms

replace github.com/fastygo/crm => ../../crm
