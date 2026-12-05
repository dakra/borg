.PHONY: build test install

build:
	go build -o bin/borg ./cmd/borg

test:
	go vet ./...
	go test -race ./...

install:
	go install ./cmd/borg
