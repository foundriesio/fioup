BINARY_NAME := fioup
BUILD_DIR := bin
MAIN := ./cmd/fioup
LINTER = golangci-lint
TAGS = disable_pkcs11
DEBS_DIR ?= $(BUILD_DIR)

PKG := main
VERSION ?= $(shell git describe --tags --always --dirty --abbrev=7 --match "v*" 2>/dev/null || echo "dev")
COMMIT  ?= $(shell git rev-parse --short=7 HEAD 2>/dev/null || echo "none")
DATE    := $(shell date -u +'%Y-%m-%dT%H:%M:%SZ')
LDFLAGS := -X '$(PKG).Version=$(VERSION)' -X '$(PKG).Commit=$(COMMIT)' -X '$(PKG).Date=$(DATE)'

.PHONY: all build clean test test-root format manpages bash-completion

all: build manpages bash-completion

build:
	@go build -ldflags "$(LDFLAGS)" -o $(BUILD_DIR)/$(BINARY_NAME) -tags $(TAGS) $(MAIN)

manpages:
	@GOOS= GOARCH= \
	go run -tags disable_pkcs11,disable_main $(MAIN) manpages $(BUILD_DIR)/man

bash-completion:
	@GOOS= GOARCH= \
	go run -tags disable_pkcs11,disable_main $(MAIN) bash-completion $(BUILD_DIR)/bash-completion

deb:
	docker build --progress=plain --output $(DEBS_DIR) -f debian/Dockerfile .

format:
	@go fmt ./...

check: format
	$(LINTER) run

test:
	@go test -tags $(TAGS) ./cmd/... ./pkg/... ./internal/...

# Runs the tests that need root and the ostree command, in a container: the
# real sysroot tests, and the boot firmware tests with a fake bootloader
# environment (test/fixtures/fake-bootenv.sh).
test-root:
	docker run --rm --privileged --tmpfs /tmp:exec -e DEBIAN_FRONTEND=noninteractive \
		-v $(CURDIR):/src -w /src golang:1.26-trixie sh -c \
		'apt-get update -qq && apt-get install -y -qq ostree >/dev/null && go test -tags $(TAGS) ./pkg/ostree/... ./pkg/state/...'

test-e2e-single-command:
	pytest test/e2e/e2e-test.py --maxfail=1 -vv -k 'test_incremental_updates[False-False-True'

test-e2e-granular:
	pytest test/e2e/e2e-test.py --maxfail=1 -vv -k 'test_incremental_updates[False-True-False'

test-e2e-daemon:
	pytest test/e2e/e2e-test.py --maxfail=1 -vv -k 'test_fioup_daemon'

test-e2e: test-e2e-granular test-e2e-single-command

preload-images:
	test/fixtures/preload-images.sh

test-integration: preload-images
	@go test -timeout 30m -v ./test/integration/ -tags $(TAGS)

clean:
	@rm -rf $(BUILD_DIR)
