.PHONY: build test delivery install

build:
	go build -o bin/borg ./cmd/borg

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

install:
	go install ./cmd/borg
