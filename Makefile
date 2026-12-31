.PHONY: build vet test

build:
	@# Without the commit in them, the programs change only when their code does.
	CGO_ENABLED=0 go build -trimpath -buildvcs=false -o . ./cmd/...

vet:
	@test -z "$$(gofmt -l cmd internal)" || { gofmt -l cmd internal; echo "run gofmt -w on these files"; exit 1; }
	go vet ./...

test: vet
	go test ./...
