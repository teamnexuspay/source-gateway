.PHONY: build test vet run

build:
	mkdir -p build
	go build -trimpath -o build/nexuspay-platform ./cmd/platform-ops

test:
	go test ./...

vet:
	go vet ./...

run:
	./scripts/buildAndRun.sh --profile local
