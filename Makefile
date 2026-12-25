# Everyday tasks. CI runs `make check`.

STATICCHECK := honnef.co/go/tools/cmd/staticcheck@v0.8.2
GOVULNCHECK := golang.org/x/vuln/cmd/govulncheck@v1.9.0

# The project's own packages, without the ones in ignored folders.
PKGS := ./cmd/... ./internal/...

.PHONY: build check fmt tidy vet lint test throwaway vuln notices badges snapshot installer demo clean

## build: the binary, in dist/
build:
	CGO_ENABLED=0 go build -trimpath -o dist/xcat-tower ./cmd/xcat-tower

## check: what CI runs first. `make -j4 -O check` runs its parts side by side
check: fmt tidy vet lint test

fmt:
	@out=$$(gofmt -l cmd internal); if [ -n "$$out" ]; then echo "not gofmt'ed:"; echo "$$out"; exit 1; fi

# go.mod and go.sum name what the code uses, and nothing is changed here.
tidy:
	go mod tidy -diff

# Management nodes are x86_64, ppc64le and aarch64.
vet:
	go vet $(PKGS)
	go vet -tags throwaway $(PKGS)
	GOARCH=ppc64le go vet $(PKGS)
	GOARCH=arm64 go vet $(PKGS)

lint:
	go run $(STATICCHECK) $(PKGS)
	go run $(STATICCHECK) -tags throwaway $(PKGS)
	shellcheck scripts/*.sh

test:
	go test -race -count=1 $(PKGS)

## throwaway: every test with those that delete, on a copy in a container that is gone after
throwaway:
	sh scripts/throwaway.sh

## vuln: known vulnerabilities in the code paths the program reaches
vuln:
	go run $(GOVULNCHECK) $(PKGS)

## notices: docs/THIRD_PARTY_NOTICES.md from what the binary is built from
notices:
	sh scripts/third-party-notices.sh

## badges: the README's badges, and the newest release in the docs' install commands
badges:
	sh scripts/badges.sh

## snapshot: a local release build in dist/, as the release workflow makes it
# goreleaser needs a newer Go than this program. Run with go run, it would pass that Go on to
# the build of this one, so it is installed on its own first.
snapshot:
	GOBIN=$(CURDIR)/build/tools go install github.com/goreleaser/goreleaser/v2@v2.19.0
	build/tools/goreleaser release --snapshot --clean --config .github/goreleaser.yaml

## installer: install that build in containers with the systems of management nodes
installer:
	sh scripts/try-installer.sh

## demo: the demo image from this work tree, opened in this terminal (needs Docker)
demo:
	docker build -f docker/demo.Dockerfile -t xcat-tower-demo .
	docker run --rm -it xcat-tower-demo

clean:
	rm -rf dist build
