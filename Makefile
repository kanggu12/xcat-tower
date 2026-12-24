# Everyday tasks. CI runs `make check`.

STATICCHECK := honnef.co/go/tools/cmd/staticcheck@v0.8.2
GOVULNCHECK := golang.org/x/vuln/cmd/govulncheck@v1.9.0

# The project's own packages, without the ones in ignored folders.
PKGS := ./cmd/... ./internal/...

.PHONY: build check fmt tidy vet lint test throwaway vuln clean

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

clean:
	rm -rf dist build
