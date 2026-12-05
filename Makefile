.PHONY: build cross test delivery reach install

build:
	go build -o bin/borg ./cmd/borg

# The borg binaries for drones on machines of another kind than this one. A
# vinculum copies the one that fits from beside its own binary.
cross: build
	GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -o bin/borg-linux-amd64 ./cmd/borg
	GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -o bin/borg-linux-arm64 ./cmd/borg
	GOOS=darwin GOARCH=arm64 CGO_ENABLED=0 go build -o bin/borg-darwin-arm64 ./cmd/borg
	GOOS=darwin GOARCH=amd64 CGO_ENABLED=0 go build -o bin/borg-darwin-amd64 ./cmd/borg

# Where Emacs finds what borg.el needs: magit-section, transient, alert and
# what those need.
ELISP ?= $(HOME)/.emacs.d/lib
ELISP_PATH ?= $(addprefix -L $(ELISP)/,compat cond-let llama transient/lisp magit/lisp alert)

test:
	go vet ./...
	go test -race ./...
	emacs -Q --batch $(ELISP_PATH) -L emacs --eval '(setq byte-compile-error-on-warn t)' -f batch-byte-compile emacs/borg.el
	rm -f emacs/borg.elc
	emacs -Q --batch $(ELISP_PATH) -L emacs -L emacs/test -l borg-test -f ert-run-tests-batch-and-exit

# Mail delivery in real Rex terminals, with the stand-in harness.
ROUNDS ?= 1
delivery:
	go test -tags rex -count=$(ROUNDS) -timeout 0 ./test/delivery/

# Drones on another machine: a second Rex server on this one, with the
# stand-in harness.
reach:
	go test -tags rex -count=1 ./test/reach/

install:
	go install ./cmd/borg
