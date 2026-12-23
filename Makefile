PREFIX ?= $(HOME)/.local
BIN := kit
DIST := dist

.PHONY: all build install uninstall test test-race test-live fmt vet tidy clean run demo blood blood-check

all: build

VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)

build:
	@mkdir -p $(DIST)
	CGO_ENABLED=0 go build -ldflags "-s -w -X github.com/andreicstoica/kit/cmd.version=$(VERSION)" -o $(DIST)/$(BIN) .

install: build
	@mkdir -p $(PREFIX)/bin
	cp $(DIST)/$(BIN) $(PREFIX)/bin/$(BIN)
	ln -sf $(BIN) $(PREFIX)/bin/kit-herdr
	@# macOS attaches com.apple.provenance to freshly-built local binaries,
	@# which can cause Gatekeeper to SIGKILL the process on launch. Ad-hoc
	@# re-signing clears the flag chain so the binary runs cleanly.
	@if [ "$$(uname)" = "Darwin" ]; then codesign --force --sign - $(PREFIX)/bin/$(BIN) 2>/dev/null || true; fi
	@echo "installed: $(PREFIX)/bin/$(BIN)"
	@echo "ensure $(PREFIX)/bin is on PATH (add to ~/.zshrc if needed)"

uninstall:
	rm -f $(PREFIX)/bin/$(BIN)
	rm -f $(PREFIX)/bin/kit-herdr

test:
	go test ./...

test-race:
	go test -race ./...

test-live:
	KIT_TEST_TWIG=1 go test ./internal/liftoff -run TestTwigLiveWorktree -v
	KIT_TEST_REX=1 go test ./internal/liftoff -run 'TestRex.*Live' -v

fmt:
	go fmt ./...

vet:
	go vet ./...

tidy:
	go mod tidy

clean:
	rm -rf $(DIST)

run:
	go run . $(ARGS)

demo:
	@command -v vhs >/dev/null || { echo "Install VHS with brew install vhs"; exit 1; }
	@mkdir -p $(DIST)
	go build -o $(DIST)/animgallery ./dev/animgallery
	vhs vhs/anim.tape

blood:
	cd blood && blood build bkit.main -o bkit

blood-check:
	cd blood && blood pkg fetch && blood check && blood lint && blood test
	$(MAKE) blood
	@# bkit must not pull in the GUI: libSystem is the only library it links.
	@test "$$(otool -L blood/bkit | tail -n +2 | grep -vc libSystem)" = 0
	BKIT="$(CURDIR)/blood/bkit" go test -count=1 ./blood/parity
