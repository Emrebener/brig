.PHONY: build vet test

build:
	CGO_ENABLED=0 go build -trimpath -o . ./cmd/...

vet:
	@test -z "$$(gofmt -l cmd internal)" || { gofmt -l cmd internal; echo "run gofmt -w on these files"; exit 1; }
	go vet ./...

test: vet
	go test ./...
