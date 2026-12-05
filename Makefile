.PHONY: build test delivery install

build:
	go build -o bin/borg ./cmd/borg

test:
	go vet ./...
	go test -race ./...
	emacs -Q --batch -L emacs -L emacs/test -l borg-test -f ert-run-tests-batch-and-exit

# Mail delivery in real Rex terminals, with the stand-in harness.
ROUNDS ?= 1
delivery:
	go test -tags rex -count=$(ROUNDS) -timeout 0 ./test/delivery/

install:
	go install ./cmd/borg
