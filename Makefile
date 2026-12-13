.PHONY: build package-local check release

GOCACHE ?= $(CURDIR)/.cache/go-build
GOFLAGS ?= -buildvcs=false

build:
	mkdir -p bin
	GOCACHE=$(GOCACHE) go build $(GOFLAGS) -o bin/ccd-curfew ./cmd/ccd-curfew

package-local:
	GOCACHE=$(GOCACHE) sh scripts/package-local.sh

check: build package-local

release: check
	@test -n "$(VERSION)" || (echo "VERSION is required, for example: make release VERSION=v1.2.3" >&2; exit 2)
	sh scripts/package-release.sh "$(VERSION)"
