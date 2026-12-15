.PHONY: tools sync dev check test build build-windows package make-module clean

# The CLI matches the library version in go.mod and stays inside this directory.
WAILS_VERSION := $(shell go list -m -f '{{.Version}}' github.com/wailsapp/wails/v3)
WAILS := $(CURDIR)/.bin/wails3
PNPM := corepack pnpm

# Wails tasks call `wails3` by name.
export PATH := $(CURDIR)/.bin:$(PATH)

tools: .bin/wails3-$(WAILS_VERSION)

.bin/wails3-$(WAILS_VERSION):
	GOBIN="$(CURDIR)/.bin" go install github.com/wailsapp/wails/v3/cmd/wails3@$(WAILS_VERSION)
	touch "$@"

# Regenerate the TypeScript bindings after changing a handler.
sync: tools
	$(WAILS) generate bindings -clean=true -ts -i
	cd frontend && $(PNPM) install --frozen-lockfile --silent

# Run with hot reload. Uses its own data folder so it never touches real data.
dev: tools
	FASTBUILD_DESKTOP_DATA_DIR="$${FASTBUILD_DESKTOP_DATA_DIR:-$(CURDIR)/.wails/data}" $(WAILS) task dev

test:
	go test ./...

check: sync
	@test -z "$$(gofmt -l main.go internal tools)" || { gofmt -l main.go internal tools; exit 1; }
	go vet ./...
	go test ./...
	cd frontend && $(PNPM) type-check && $(PNPM) lint && $(PNPM) test && $(PNPM) build

build: tools
	$(WAILS) task build

build-windows: tools
	$(WAILS) task build GOOS=windows ARCH=amd64

package: tools
	$(WAILS) task package

# Add a module and wire it: make make-module NAME=project
make-module:
	go run ./tools/module "$(NAME)"
	$(MAKE) sync

clean:
	rm -rf bin .task
