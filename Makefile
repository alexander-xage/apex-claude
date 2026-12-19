# Installing is scripts/install.sh and scripts/uninstall.sh; these targets forward their options.
# Unset variables are not forwarded, so the scripts own every default (see scripts/install.sh --help).
#   WORKFLOW=orchestration|multi-agent|both   HARNESS=agents,claude,codex,gemini,t3,custom   SKILLS_DIR=DIR
#   PREFIX=DIR   CONFIG_DIR=DIR (alias CLAUDE_DIR)   WITH_OUTPUT_STYLE=yes|no   WITH_CLAUDE_MODS=yes|no
#   WITH_APP=yes|no (macOS Apple Silicon arm64 only)   APP_DIR=DIR (default /Applications)
#   CHECK_PONYTAIL=1   YES=1   BIN=FILE
CONFIG_DIR ?= $(CLAUDE_DIR)
flag = $(if $($(1)),$(2) "$($(1))")
onoff = $(if $($(1)),$(2)=$(if $(filter no 0 false,$($(1))),no,yes))
COMMON = $(call flag,PREFIX,--prefix) $(call flag,CONFIG_DIR,--config-dir) $(call flag,SKILLS_DIR,--skills-dir) $(call flag,APP_DIR,--app-dir)
INSTALL_ARGS = $(COMMON) $(call flag,WORKFLOW,--workflow) $(call flag,HARNESS,--harness) \
  $(call onoff,WITH_OUTPUT_STYLE,--with-output-style) $(call onoff,WITH_CLAUDE_MODS,--with-claude-mods) \
  $(call onoff,WITH_APP,--with-app) \
  $(if $(CHECK_PONYTAIL),--check-ponytail) $(if $(YES),--yes) $(call flag,BIN,--bin)

.PHONY: build test install install-custom install-orchestration install-multi-agent uninstall check
.PHONY: app-frontend app-test app-soak app-build app-dev app-package-darwin app-package-linux app-package-windows
.PHONY: app-canary-build app-canary-install app-active-install

# The apex CLI builds and tests with GOWORK=off: it never resolves the app/ (Wails) module graph.
build:
	GOWORK=off go build -trimpath -o bin/apex ./cmd/apex

install:
	sh scripts/install.sh $(INSTALL_ARGS)

install-custom:
	sh scripts/install.sh $(INSTALL_ARGS) --interactive

install-orchestration:
	sh scripts/install.sh $(INSTALL_ARGS) --workflow orchestration

install-multi-agent:
	sh scripts/install.sh $(INSTALL_ARGS) --workflow multi-agent

uninstall:
	sh scripts/uninstall.sh $(COMMON)

check:
	sh scripts/install.sh $(INSTALL_ARGS) --check

test:
	GOWORK=off go test ./...
	@if command -v node >/dev/null; then node scripts/check-pr-review.mjs; else echo "skipped scripts/check-pr-review.mjs: node is not on PATH"; fi
	@if [ -f scripts/check-terms.mjs ] && command -v node >/dev/null; then node scripts/check-terms.mjs; else echo "skipped scripts/check-terms.mjs: missing or node is not on PATH"; fi

# ApexCode (app/, Wails v3 + Svelte). Native Linux builds use cgo GTK4 + WebKitGTK 6.0, which needs
# libgtk-4-dev and libwebkitgtk-6.0-dev (Debian/Ubuntu). Without those headers APP_TAGS defaults to purego, which
# compiles and tests with no headers; running the app then needs only the libwebkitgtk-6.0-4 runtime.
# Override with APP_TAGS= (cgo) or APP_TAGS=gtk3 (WebKit2GTK 4.1).
APP_TAGS ?= $(shell [ "$$(uname -s)" = Linux ] && ! pkg-config --exists gtk4 webkitgtk-6.0 2>/dev/null && echo purego)
APP_GO_TAGS = $(if $(APP_TAGS),-tags $(APP_TAGS))
APP_CGO = $(if $(filter purego,$(subst $(comma), ,$(APP_TAGS))),CGO_ENABLED=0)
APP_DARWIN_ENV = $(if $(filter Darwin,$(shell uname -s)),CGO_ENABLED=1 GOOS=darwin GOARCH=arm64 MACOSX_DEPLOYMENT_TARGET=13.0 CGO_CFLAGS=-mmacosx-version-min=13.0 CGO_LDFLAGS=-mmacosx-version-min=13.0)
comma := ,

app-frontend:
	cd app/frontend && if [ -f package-lock.json ]; then npm ci; else npm install; fi && npm run build

app-test:
	cd app && $(APP_DARWIN_ENV) go vet $(APP_GO_TAGS) ./... && $(APP_DARWIN_ENV) go test -race $(APP_GO_TAGS) ./...
	@if [ -f app/frontend/package.json ]; then cd app/frontend && npm run check && npm test; else echo "skipped frontend checks: app/frontend/package.json missing"; fi

app-build: app-frontend
	@if [ "$$(uname -s)" = "Darwin" ] && [ "$$(uname -m)" != "arm64" ]; then \
		echo "ApexCode on macOS requires Apple Silicon (M-series, arm64); Intel Macs are not supported" >&2; exit 1; \
	fi
	cd app && $(APP_DARWIN_ENV) $(APP_CGO) go build -trimpath $(APP_GO_TAGS) -o ../bin/apexcode .

app-canary-build: app-frontend
	@if [ "$$(uname -s)" = "Darwin" ] && [ "$$(uname -m)" != "arm64" ]; then \
		echo "ApexCode Canary on macOS requires Apple Silicon (M-series, arm64); Intel Macs are not supported" >&2; exit 1; \
	fi
	cd app && $(APP_DARWIN_ENV) $(APP_CGO) go build -tags production -trimpath -ldflags="-w -s -X apex/app/internal/shell.BuildChannel=canary" -o ../bin/apexcode-canary .

app-canary-install: app-canary-build
	@set -e; \
	if [ "$$(uname -s)" != "Darwin" ]; then echo "app-canary-install requires macOS" >&2; exit 1; fi; \
	STAGE="$$(mktemp -d)"; \
	mkdir -p "$$STAGE/ApexCode Canary.app/Contents/MacOS" "$$STAGE/ApexCode Canary.app/Contents/Resources"; \
	cp bin/apexcode-canary "$$STAGE/ApexCode Canary.app/Contents/MacOS/apexcode-canary"; \
	cp app/build/darwin/Info.canary.plist "$$STAGE/ApexCode Canary.app/Contents/Info.plist"; \
	cp app/build/darwin/icons.icns "$$STAGE/ApexCode Canary.app/Contents/Resources/icons.icns"; \
	if [ -f app/build/darwin/Assets.car ]; then cp app/build/darwin/Assets.car "$$STAGE/ApexCode Canary.app/Contents/Resources/Assets.car"; fi; \
	if [ -f bin/apex-servo-worker ]; then \
		mkdir -p "$$STAGE/ApexCode Canary.app/Contents/Helpers"; \
		cp bin/apex-servo-worker "$$STAGE/ApexCode Canary.app/Contents/Helpers/apex-servo-worker"; \
	fi; \
	: >"$$STAGE/ApexCode Canary.app/Contents/Resources/.apex-installed"; \
	xattr -cr "$$STAGE/ApexCode Canary.app"; \
	codesign --force --deep --sign - "$$STAGE/ApexCode Canary.app"; \
	codesign --verify --deep --strict "$$STAGE/ApexCode Canary.app"; \
	pkill -x apexcode-canary 2>/dev/null || true; sleep 0.4; \
	rm -rf "/Applications/ApexCode Canary.app" && mv "$$STAGE/ApexCode Canary.app" "/Applications/ApexCode Canary.app"; \
	rm -rf "$$STAGE"; \
	open "/Applications/ApexCode Canary.app"

app-active-install: app-frontend
	@set -e; \
	if [ "$$(uname -s)" != "Darwin" ]; then echo "app-active-install requires macOS" >&2; exit 1; fi; \
	(cd app && $(APP_DARWIN_ENV) go build -tags production -trimpath -ldflags="-w -s" -o bin/apexcode .); \
	cp app/bin/apexcode bin/apexcode.tmp && mv -f bin/apexcode.tmp bin/apexcode; \
	STAGE="$$(mktemp -d)"; \
	mkdir -p "$$STAGE/ApexCode.app/Contents/MacOS" "$$STAGE/ApexCode.app/Contents/Resources"; \
	cp app/bin/apexcode "$$STAGE/ApexCode.app/Contents/MacOS/apexcode"; \
	cp app/build/darwin/Info.plist "$$STAGE/ApexCode.app/Contents/Info.plist"; \
	cp app/build/darwin/icons.icns "$$STAGE/ApexCode.app/Contents/Resources/icons.icns"; \
	if [ -f app/build/darwin/Assets.car ]; then cp app/build/darwin/Assets.car "$$STAGE/ApexCode.app/Contents/Resources/Assets.car"; fi; \
	if [ -f bin/apex-servo-worker ]; then \
		mkdir -p "$$STAGE/ApexCode.app/Contents/Helpers"; \
		cp bin/apex-servo-worker "$$STAGE/ApexCode.app/Contents/Helpers/apex-servo-worker"; \
	fi; \
	: >"$$STAGE/ApexCode.app/Contents/Resources/.apex-installed"; \
	xattr -cr "$$STAGE/ApexCode.app"; \
	codesign --force --deep --sign - "$$STAGE/ApexCode.app"; \
	codesign --verify --deep --strict "$$STAGE/ApexCode.app"; \
	pkill -x apexcode 2>/dev/null || true; sleep 0.4; \
	rm -rf "/Applications/ApexCode.app" && mv "$$STAGE/ApexCode.app" "/Applications/ApexCode.app"; \
	rm -rf "$$STAGE"; \
	open "/Applications/ApexCode.app"

app-soak:
	cd app && $(APP_DARWIN_ENV) APEXCODE_SOAK_DURATION="$${APEXCODE_SOAK_DURATION:-30s}" go test -v -race $(APP_GO_TAGS) -run TestEightThreadStreamingSoak ./internal/shell

app-dev:
	cd app && wails3 dev -config ./build/config.yml

# Platform installer packaging targets. Native installers require OS-specific toolchains (see docs/apexcode.md):
# - macOS: Apple Silicon (M-series, arm64) host with Xcode Command Line Tools (codesign, hdiutil), plus optional wails3 CLI. Intel Macs are not supported.
# - Linux: wails3 CLI + libgtk-4-dev, libwebkitgtk-6.0-dev, libx11-dev (Ubuntu 24.04+ / Debian 13+).
# - Windows: wails3 CLI + NSIS (makensis).
app-package-darwin: app-frontend
	@set -e; \
	if [ "$$(uname -s)" != "Darwin" ]; then \
		echo "app-package-darwin requires a macOS Apple Silicon (arm64) host (codesign, hdiutil)" >&2; exit 1; \
	fi; \
	if [ "$$(uname -m)" != "arm64" ]; then \
		echo "app-package-darwin requires Apple Silicon (M-series, arm64); Intel Macs are not supported" >&2; exit 1; \
	fi; \
	if command -v wails3 >/dev/null 2>&1; then \
		cd app && ARCH=arm64 wails3 task darwin:package:dmg; \
	else \
		cd app && mkdir -p bin && \
		CGO_ENABLED=1 GOOS=darwin GOARCH=arm64 MACOSX_DEPLOYMENT_TARGET=13.0 CGO_CFLAGS=-mmacosx-version-min=13.0 CGO_LDFLAGS=-mmacosx-version-min=13.0 go build -tags production -trimpath -ldflags="-w -s" -o bin/apexcode . && \
		rm -rf bin/ApexCode.app && mkdir -p bin/ApexCode.app/Contents/MacOS bin/ApexCode.app/Contents/Resources && \
		cp bin/apexcode bin/ApexCode.app/Contents/MacOS/apexcode && \
		cp build/darwin/Info.plist bin/ApexCode.app/Contents/Info.plist && \
		cp build/darwin/icons.icns bin/ApexCode.app/Contents/Resources/icons.icns && \
		if [ -f build/darwin/Assets.car ]; then cp build/darwin/Assets.car bin/ApexCode.app/Contents/Resources/Assets.car; fi && \
		xattr -cr bin/ApexCode.app && codesign --force --deep --sign - bin/ApexCode.app && codesign --verify --deep --strict bin/ApexCode.app && \
		STAGE="$$(mktemp -d)" && cp -R bin/ApexCode.app "$$STAGE/ApexCode.app" && ln -s /Applications "$$STAGE/Applications" && \
		hdiutil create -volname "ApexCode" -srcfolder "$$STAGE" -ov -format UDZO bin/ApexCode-darwin-arm64.dmg && \
		rm -rf "$$STAGE"; \
	fi

app-package-linux: app-frontend
	@command -v wails3 >/dev/null 2>&1 || { echo "app-package-linux requires wails3 on PATH (go install github.com/wailsapp/wails/v3/cmd/wails3@v3.1.0)" >&2; exit 1; }
	cd app && GOARCH="$${GOARCH:-$$(go env GOARCH)}" wails3 task linux:package:release

app-package-windows: app-frontend
	@command -v wails3 >/dev/null 2>&1 || { echo "app-package-windows requires wails3 on PATH (go install github.com/wailsapp/wails/v3/cmd/wails3@v3.1.0)" >&2; exit 1; }
	@command -v makensis >/dev/null 2>&1 || { echo "app-package-windows requires NSIS (makensis) on PATH" >&2; exit 1; }
	cd app && ARCH="$${ARCH:-amd64}" wails3 task windows:package
