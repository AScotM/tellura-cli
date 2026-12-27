GO ?= go
PREFIX ?= /usr/local
DESTDIR ?=
BINDIR ?= $(PREFIX)/bin

.PHONY: all build test vet fmt install uninstall clean

all: build

build: tellura

tellura: $(wildcard *.go) go.mod $(wildcard snapshots/*.json)
	$(GO) build -buildvcs=false -trimpath -o tellura .

test:
	$(GO) test ./...

vet:
	$(GO) vet ./...

fmt:
	$(GO) fmt ./...

install: tellura
	install -d "$(DESTDIR)$(BINDIR)"
	install -m 0755 tellura "$(DESTDIR)$(BINDIR)/tellura"

uninstall:
	rm -f "$(DESTDIR)$(BINDIR)/tellura"

clean:
	rm -f tellura
