.PHONY: build install test lint run clean demo-gifs

BINARY=slk
BUILD_DIR=bin
# goolm,sqlite_fts5 compile in the Matrix engine (slk --matrix); see
# internal/matrix. TAGS= builds a Slack-only slk.
TAGS ?= goolm,sqlite_fts5

build:
	go build -tags '$(TAGS)' -ldflags="-s -w" -trimpath -o $(BUILD_DIR)/$(BINARY) ./cmd/slk

install:
	go install -tags '$(TAGS)' -ldflags="-s -w" -trimpath ./cmd/slk

test:
	go test -tags '$(TAGS)' ./... -v -race

lint:
	golangci-lint run --build-tags '$(TAGS)' ./...

run: build
	./$(BUILD_DIR)/$(BINARY)

clean:
	rm -rf $(BUILD_DIR)

# Renders docs/assets/demo/*.gif from their VHS tapes (settings.tape is
# shared, not rendered). Needs vhs: run inside `nix develop`, or see
# https://github.com/charmbracelet/vhs. Not run in CI.
demo-gifs: build
	@command -v vhs >/dev/null || { echo "vhs not found: run 'nix develop' or install charmbracelet/vhs"; exit 1; }
	@for tape in docs/assets/demo/*.tape; do \
		case $$tape in */settings.tape) continue;; esac; \
		echo "vhs $$tape"; vhs $$tape || exit 1; \
	done
