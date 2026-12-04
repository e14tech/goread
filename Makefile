# Build a static goread.

.PHONY: build test fmt vet

build:
	CGO_ENABLED=0 go build -o goread .

test:
	go test -race ./...

fmt:
	gofmt -w .

vet:
	go vet ./...
