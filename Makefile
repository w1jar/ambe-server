VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -s -w -X main.version=$(VERSION)

# --- Debian packaging / apt repository (see packaging/) ---------------------
# Owner, repo and URL of the public apt repository, in one place. The release
# workflow (.github/workflows/release.yml) has matching env values.
APT_OWNER ?= w1jar
APT_REPO  ?= ambe-server
APT_URL   ?= https://$(APT_OWNER).github.io/$(APT_REPO)

# nfpm needs a newer Go than go.mod (>= 1.25), so go fetches a pinned
# toolchain to build it (setup-go v6 sets GOTOOLCHAIN=local, so it is set here
# explicitly). It is pinned, not "auto": auto takes the newest release that
# Go's module proxy lists, and in December 2026 the proxy listed go1.26.12
# before the checksum database had it, so every build failed with a 404 until
# it was pinned. To move on: pick a release on https://go.dev/dl/ (one that
# `curl https://sum.golang.org/lookup/golang.org/toolchain@v0.0.1-goX.Y.Z.linux-amd64`
# finds), and raise it when a newer nfpm needs a newer Go. Override with
# `make debs NFPM_GO=go1.X.Y`.
NFPM_VERSION ?= v2.46.3
NFPM_GO ?= go1.26.11
NFPM = GOTOOLCHAIN=$(NFPM_GO) go run github.com/goreleaser/nfpm/v2/cmd/nfpm@$(NFPM_VERSION)

# Package version: tag vX.Y.Z -> X.Y.Z. Untagged (test builds, e.g. try/* branches):
# NEXT~dev.N.g<sha>, N commits after the last release tag vX.Y.Z. NEXT is the
# higher of X.Y.(Z+1) and the top "## [A.B.C]" heading of CHANGELOG.md, so a branch
# aiming at a minor release (1.1.0 after v1.0.9) builds 1.1.0~dev.N.g<sha>. The
# tilde sorts it BELOW the release NEXT (and its betas), so that release installs
# over it with no downgrade, and above any smaller release in between. Without any
# release tag (a fresh repository): 0.0.1~dev.N.g<shortsha>, N = commits on HEAD.
# A dev version always matches ^[0-9]+\.[0-9]+\.[0-9]+~dev\.[0-9]+\.g[0-9a-f]{7,40}$
GIT_TAG     := $(shell git describe --tags --exact-match --match 'v[0-9]*.[0-9]*.[0-9]*' --exclude '*-*' 2>/dev/null)
GIT_DESC    := $(shell git describe --tags --long --match 'v[0-9]*.[0-9]*.[0-9]*' --exclude '*-*' 2>/dev/null)
DEV_PATCH   := $(if $(GIT_DESC),$(shell echo '$(GIT_DESC)' | sed -E 's/^v([0-9]+\.[0-9]+)\.([0-9]+)-.*$$/\1 \2/' | awk '{printf "%s.%d", $$1, $$2 + 1}'))
DEV_LOG     := $(shell sed -nE 's/^## \[([0-9]+\.[0-9]+\.[0-9]+)\].*/\1/p' CHANGELOG.md 2>/dev/null | head -n 1)
DEV_NEXT    := $(shell printf '%s\n%s\n' '$(DEV_PATCH)' '$(DEV_LOG)' | sort -V | tail -n 1)
DEV_VERSION := $(if $(GIT_DESC),$(DEV_NEXT)~dev.$(shell echo '$(GIT_DESC)' | sed -E 's/^.*-([0-9]+)-(g[0-9a-f]+)$$/\1.\2/'),0.0.1~dev.$(shell git rev-list --count HEAD 2>/dev/null || echo 0).g$(shell git rev-parse --short HEAD 2>/dev/null || echo unknown))
DEB_VERSION ?= $(if $(GIT_TAG),$(patsubst v%,%,$(GIT_TAG)),$(DEV_VERSION))
DEB_LDFLAGS  = -s -w -X main.version=$(DEB_VERSION)
ARCHES      := arm64 amd64 armhf

.PHONY: print-version build test test-race vet clean deb debs

build:
	CGO_ENABLED=0 go build -trimpath -ldflags "$(LDFLAGS)" -o bin/ambe-server ./cmd/ambe-server

test:
	go test ./...

test-race:
	go test -race ./...

vet:
	go vet ./...

# make deb ARCH=arm64|amd64|armhf  ->  dist/ambe-server_<version>_<arch>.deb
deb:
	@case "$(ARCH)" in \
	  arm64) goarch=arm64 ;; \
	  amd64) goarch=amd64 ;; \
	  armhf) goarch=arm; export GOARM=6 ;; \
	  *) echo "usage: make deb ARCH=arm64|amd64|armhf"; exit 2 ;; \
	esac; \
	d=dist/build/$(ARCH); mkdir -p $$d; \
	CGO_ENABLED=0 GOOS=linux GOARCH=$$goarch go build -trimpath -ldflags "$(DEB_LDFLAGS)" -o $$d/ambe-server ./cmd/ambe-server || exit 1; \
	sed "s|@BUILD_DIR@|$$d|g" packaging/nfpm.yaml > $$d/nfpm.yaml; \
	VERSION="$(DEB_VERSION)" ARCH="$(ARCH)" $(NFPM) package -f $$d/nfpm.yaml -p deb -t dist/

# All architectures -> dist/*.deb
debs:
	@for a in $(ARCHES); do $(MAKE) deb ARCH=$$a || exit 1; done

clean:
	rm -rf bin dist

print-version:
	@echo $(DEB_VERSION)
