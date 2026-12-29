GO ?= go
PLATFORMS := linux-amd64 linux-arm64 darwin-amd64 darwin-arm64 windows-amd64 windows-arm64

.PHONY: build package

build:
	@set -eu; \
	name=$$(jq -er .name plugin.json); \
	mkdir -p bin; \
	target="bin/kite-plugin-$$name"; \
	if [ "$$($(GO) env GOOS)" = windows ]; then target="$$target.exe"; fi; \
	$(GO) build -trimpath -o "$$target" .

package:
	@set -eu; \
	name=$$(jq -er .name plugin.json); \
	version=$$(jq -er .version plugin.json); \
	output="$(CURDIR)/dist"; \
	staging=$$(mktemp -d); \
	trap 'rm -rf "$$staging"' EXIT; \
	mkdir -p "$$output"; \
	for platform in $(PLATFORMS) any; do \
		bundle="$$staging/$$platform"; \
		mkdir -p "$$bundle"; \
		cp plugin.json mcp.json LICENSE "$$bundle/"; \
		cp -R skills "$$bundle/"; \
		if [ -d assets ]; then cp -R assets "$$bundle/"; fi; \
		if [ "$$platform" != any ]; then \
			os=$${platform%-*}; arch=$${platform#*-}; \
			mkdir "$$bundle/bin"; \
			binary="$$bundle/bin/kite-plugin-$$name"; \
			if [ "$$os" = windows ]; then \
				binary="$$binary.exe"; \
				jq --arg command "./bin/kite-plugin-$$name.exe" '.mcpServers[].command = $$command' mcp.json > "$$bundle/mcp.json"; \
			fi; \
			CGO_ENABLED=0 GOOS="$$os" GOARCH="$$arch" $(GO) build -trimpath -o "$$binary" .; \
		fi; \
		archive="$$staging/$$name-$$version-$$platform.zip"; \
		(cd "$$bundle" && zip -q -r "$$archive" .); \
		mv "$$archive" "$$output/"; \
	done
