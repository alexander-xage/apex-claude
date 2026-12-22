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
.PHONY: cef-sdk cef-helper remote-helpers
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

# ApexCode (app/, cross-platform Go + CEF C-API + Svelte).
# Without -tags cef (default for app-test), pure-Go stubs compile with zero CEF headers.
# Build targets (app-build, app-canary-build, app-canary-install, app-active-install, app-package-*)
# fetch the pinned CEF 156 SDK via scripts/fetch-cef.sh and compile with -tags cef.
CEF_DIR ?= $(shell sh scripts/fetch-cef.sh 2>/dev/null)
APP_TAGS ?=
APP_GO_TAGS = $(if $(APP_TAGS),-tags $(APP_TAGS))
APP_CEF_TAGS = cef$(if $(APP_TAGS),$(comma)$(APP_TAGS))
APP_CEF_GO_TAGS = -tags $(APP_CEF_TAGS)
APP_DARWIN_ENV = $(if $(filter Darwin,$(shell uname -s)),CGO_ENABLED=1 GOOS=darwin GOARCH=arm64 MACOSX_DEPLOYMENT_TARGET=13.0 CGO_CFLAGS=-mmacosx-version-min=13.0 CGO_LDFLAGS=-mmacosx-version-min=13.0)
APP_CEF_CFLAGS = $(if $(filter Darwin,$(shell uname -s)),-mmacosx-version-min=13.0 -I$(CEF_DIR),-I$(CEF_DIR))
APP_CEF_LDFLAGS = $(if $(filter Darwin,$(shell uname -s)),-mmacosx-version-min=13.0)
APP_CEF_ENV = CGO_ENABLED=1 $(if $(filter Darwin,$(shell uname -s)),GOOS=darwin GOARCH=arm64 MACOSX_DEPLOYMENT_TARGET=13.0) CGO_CFLAGS='$(APP_CEF_CFLAGS)' CGO_LDFLAGS='$(APP_CEF_LDFLAGS)'
comma := ,

REMOTE_HELPER_VERSION ?= 0.1.0

# Write checksums.json for all apex-remote binaries in directory $(1).
define write_helpers_checksums
	sha256_file() { \
		if command -v sha256sum >/dev/null 2>&1; then \
			sha256sum "$$1" | awk '{print $$1}'; \
		else \
			shasum -a 256 "$$1" | awk '{print $$1}'; \
		fi; \
	}; \
	{ \
		printf '{\n  "version": "%s",\n  "protocolVersion": 1,\n  "binaries": [\n' "$(REMOTE_HELPER_VERSION)"; \
		first=1; \
		for entry in \
			"darwin:arm64:apex-remote-darwin-arm64" \
			"linux:amd64:apex-remote-linux-amd64" \
			"linux:arm64:apex-remote-linux-arm64" \
			"windows:amd64:apex-remote-windows-amd64.exe"; do \
			OS="$${entry%%:*}"; REST="$${entry#*:}"; \
			ARCH="$${REST%%:*}"; FILE="$${REST#*:}"; \
			PATH_BIN="$(1)/$$FILE"; \
			[ -f "$$PATH_BIN" ] || continue; \
			HASH="$$(sha256_file "$$PATH_BIN")"; \
			SIZE="$$(wc -c < "$$PATH_BIN" | tr -d ' ')"; \
			if [ "$$first" -eq 0 ]; then printf ',\n'; fi; \
			first=0; \
			printf '    {"os": "%s", "arch": "%s", "filename": "%s", "sha256": "%s", "sizeBytes": %s}' "$$OS" "$$ARCH" "$$FILE" "$$HASH" "$$SIZE"; \
		done; \
		printf '\n  ]\n}\n'; \
	} > "$(1)/checksums.json"
endef

# Cross-compiled standalone apex-remote helpers bundled with ApexCode.
remote-helpers:
	@set -e; \
	mkdir -p bin/helpers; \
	GOOS=darwin  GOARCH=arm64 CGO_ENABLED=0 GOWORK=off go build -trimpath -ldflags="-w -s -X main.Version=$(REMOTE_HELPER_VERSION)" -o bin/helpers/apex-remote-darwin-arm64 ./cmd/apex-remote; \
	GOOS=linux   GOARCH=amd64 CGO_ENABLED=0 GOWORK=off go build -trimpath -ldflags="-w -s -X main.Version=$(REMOTE_HELPER_VERSION)" -o bin/helpers/apex-remote-linux-amd64 ./cmd/apex-remote; \
	GOOS=linux   GOARCH=arm64 CGO_ENABLED=0 GOWORK=off go build -trimpath -ldflags="-w -s -X main.Version=$(REMOTE_HELPER_VERSION)" -o bin/helpers/apex-remote-linux-arm64 ./cmd/apex-remote; \
	GOOS=windows GOARCH=amd64 CGO_ENABLED=0 GOWORK=off go build -trimpath -ldflags="-w -s -X main.Version=$(REMOTE_HELPER_VERSION)" -o bin/helpers/apex-remote-windows-amd64.exe ./cmd/apex-remote; \
	if [ "$$(uname -s)" = "Darwin" ]; then \
		codesign --force --sign - bin/helpers/apex-remote-darwin-arm64; \
	fi; \
	$(call write_helpers_checksums,bin/helpers)

# Reusable macOS CEF bundle assembler: $(1)=app_dir $(2)=bundle_name $(3)=bundle_id $(4)=main_bin $(5)=plist_src $(6)=marker(0|1)
define bundle_cef_darwin
	mkdir -p "$(1)/Contents/MacOS" "$(1)/Contents/Resources" "$(1)/Contents/Frameworks"; \
	cp "$(4)" "$(1)/Contents/MacOS/$$(basename "$(4)")"; \
	cp "$(5)" "$(1)/Contents/Info.plist"; \
	cp app/build/darwin/icons.icns "$(1)/Contents/Resources/icons.icns"; \
	if [ -f app/build/darwin/Assets.car ]; then cp app/build/darwin/Assets.car "$(1)/Contents/Resources/Assets.car"; fi; \
	if [ "$(6)" = "1" ]; then : >"$(1)/Contents/Resources/.apex-installed"; fi; \
	printf 'APPL????' >"$(1)/Contents/PkgInfo"; \
	FW_DEST="$(1)/Contents/Frameworks/Chromium Embedded Framework.framework"; \
	mkdir -p "$$FW_DEST/Versions/A"; \
	cp -R "$(CEF_DIR)/Release/Chromium Embedded Framework.framework/"* "$$FW_DEST/Versions/A/"; \
	ln -sfn A "$$FW_DEST/Versions/Current"; \
	ln -sfn "Versions/A/Chromium Embedded Framework" "$$FW_DEST/Chromium Embedded Framework"; \
	ln -sfn Versions/A/Libraries "$$FW_DEST/Libraries"; \
	ln -sfn Versions/A/Resources "$$FW_DEST/Resources"; \
	for spec in \
		":helper" \
		" (Alerts):helper.alerts" \
		" (GPU):helper.gpu" \
		" (Plugin):helper.plugin" \
		" (Renderer):helper.renderer"; do \
		SUFFIX="$${spec%%:*}"; \
		ID_SFX="$${spec##*:}"; \
		HNAME="$(2) Helper$${SUFFIX}"; \
		HAPP="$(1)/Contents/Frameworks/$${HNAME}.app"; \
		mkdir -p "$$HAPP/Contents/MacOS"; \
		cp bin/apexcode-helper "$$HAPP/Contents/MacOS/$${HNAME}"; \
		chmod +x "$$HAPP/Contents/MacOS/$${HNAME}"; \
		printf 'APPL????' >"$$HAPP/Contents/PkgInfo"; \
		printf '<?xml version="1.0" encoding="UTF-8"?>\n<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">\n<plist version="1.0">\n<dict>\n\t<key>CFBundleExecutable</key>\n\t<string>%s</string>\n\t<key>CFBundleIdentifier</key>\n\t<string>%s.%s</string>\n\t<key>CFBundleName</key>\n\t<string>%s</string>\n\t<key>CFBundlePackageType</key>\n\t<string>APPL</string>\n\t<key>CFBundleShortVersionString</key>\n\t<string>1.0.0</string>\n\t<key>CFBundleVersion</key>\n\t<string>1.0.0</string>\n\t<key>LSMinimumSystemVersion</key>\n\t<string>13.0.0</string>\n\t<key>LSUIElement</key>\n\t<true/>\n\t<key>NSSupportsAutomaticGraphicsSwitching</key>\n\t<true/>\n</dict>\n</plist>\n' \
			"$$HNAME" "$(3)" "$$ID_SFX" "$$HNAME" >"$$HAPP/Contents/Info.plist"; \
	done; \
	if [ -d bin/helpers ]; then \
		mkdir -p "$(1)/Contents/Resources/helpers"; \
		cp bin/helpers/* "$(1)/Contents/Resources/helpers/"; \
		for hf in "$(1)/Contents/Resources/helpers/apex-remote-"*; do \
			[ -f "$$hf" ] || continue; \
			case "$$hf" in *.exe) ;; *) chmod +x "$$hf" ;; esac; \
		done; \
	fi; \
	xattr -cr "$(1)"; \
	codesign --force --sign - "$$FW_DEST"; \
	for spec in "" " (Alerts)" " (GPU)" " (Plugin)" " (Renderer)"; do \
		codesign --force --sign - "$(1)/Contents/Frameworks/$(2) Helper$${spec}.app"; \
	done; \
	if [ -f "$(1)/Contents/Resources/helpers/apex-remote-darwin-arm64" ]; then \
		codesign --force --sign - "$(1)/Contents/Resources/helpers/apex-remote-darwin-arm64"; \
		$(call write_helpers_checksums,$(1)/Contents/Resources/helpers); \
	fi; \
	codesign --force --sign - "$(1)"; \
	codesign --verify --deep --strict "$(1)"
endef

cef-sdk:
	@sh scripts/fetch-cef.sh

cef-helper:
	@set -e; \
	SDK="$$(sh scripts/fetch-cef.sh)"; \
	mkdir -p bin; \
	if [ "$$(uname -s)" = "Darwin" ]; then \
		if [ "$$(uname -m)" != "arm64" ]; then echo "ApexCode on macOS requires Apple Silicon (arm64)" >&2; exit 1; fi; \
		clang -O2 -mmacosx-version-min=13.0 -arch arm64 -I"$$SDK" -o bin/apexcode-helper app/cmd/cef-helper/main.c -ldl; \
	elif [ "$$(uname -s)" = "Linux" ]; then \
		cc -O2 -I"$$SDK" -o bin/apexcode-helper app/cmd/cef-helper/main.c -ldl; \
	else \
		CC_BIN="$${CC:-gcc}"; \
		command -v "$$CC_BIN" >/dev/null 2>&1 || CC_BIN=clang; \
		command -v "$$CC_BIN" >/dev/null 2>&1 || CC_BIN=cc; \
		"$$CC_BIN" -O2 -mwindows -I"$$SDK" -o bin/apexcode-helper.exe app/cmd/cef-helper/main.c; \
	fi

app-frontend:
	cd app/frontend && if [ -f package-lock.json ]; then npm ci; else npm install; fi && npm run build

app-test:
	cd app && $(APP_DARWIN_ENV) go vet $(APP_GO_TAGS) ./... && $(APP_DARWIN_ENV) go test -race $(APP_GO_TAGS) ./...
	@if [ -f app/frontend/package.json ]; then cd app/frontend && npm run check && npm test; else echo "skipped frontend checks: app/frontend/package.json missing"; fi

app-build: app-frontend cef-helper remote-helpers
	@if [ "$$(uname -s)" = "Darwin" ] && [ "$$(uname -m)" != "arm64" ]; then \
		echo "ApexCode on macOS requires Apple Silicon (M-series, arm64); Intel Macs are not supported" >&2; exit 1; \
	fi
	cd app && $(APP_CEF_ENV) go build -trimpath $(APP_CEF_GO_TAGS) -o ../bin/apexcode .

app-canary-build: app-frontend cef-helper remote-helpers
	@if [ "$$(uname -s)" = "Darwin" ] && [ "$$(uname -m)" != "arm64" ]; then \
		echo "ApexCode Canary on macOS requires Apple Silicon (M-series, arm64); Intel Macs are not supported" >&2; exit 1; \
	fi
	cd app && $(APP_CEF_ENV) go build -tags "production,cef" -trimpath -ldflags="-w -s -X apex/app/internal/shell.BuildChannel=canary" -o ../bin/apexcode-canary .

app-canary-install: app-canary-build
	@set -e; \
	if [ "$$(uname -s)" != "Darwin" ]; then echo "app-canary-install requires macOS" >&2; exit 1; fi; \
	CEF_DIR="$$(sh scripts/fetch-cef.sh)"; \
	STAGE="$$(mktemp -d)"; \
	trap 'rm -rf "$$STAGE"' EXIT; \
	$(call bundle_cef_darwin,$$STAGE/ApexCode Canary.app,ApexCode Canary,dev.apex.apexcode.canary,bin/apexcode-canary,app/build/darwin/Info.canary.plist,1); \
	pkill -x apexcode-canary 2>/dev/null || true; sleep 0.4; \
	rm -rf "/Applications/ApexCode Canary.app" && mv "$$STAGE/ApexCode Canary.app" "/Applications/ApexCode Canary.app"; \
	if [ "$(OPEN)" = "bg" ]; then \
		open -g -j "/Applications/ApexCode Canary.app"; \
	elif [ "$(OPEN)" = "1" ]; then \
		open "/Applications/ApexCode Canary.app"; \
	fi

app-active-install: app-frontend cef-helper remote-helpers
	@set -e; \
	if [ "$$(uname -s)" != "Darwin" ]; then echo "app-active-install requires macOS" >&2; exit 1; fi; \
	CEF_DIR="$$(sh scripts/fetch-cef.sh)"; \
	(cd app && CEF_DIR="$$CEF_DIR" $(APP_CEF_ENV) go build -tags "production,cef" -trimpath -ldflags="-w -s" -o ../bin/apexcode .); \
	STAGE="$$(mktemp -d)"; \
	trap 'rm -rf "$$STAGE"' EXIT; \
	$(call bundle_cef_darwin,$$STAGE/ApexCode.app,ApexCode,dev.apex.apexcode,bin/apexcode,app/build/darwin/Info.plist,1); \
	pkill -x apexcode 2>/dev/null || true; sleep 0.4; \
	rm -rf "/Applications/ApexCode.app" && mv "$$STAGE/ApexCode.app" "/Applications/ApexCode.app"; \
	open "/Applications/ApexCode.app"

app-soak:
	cd app && $(APP_DARWIN_ENV) APEXCODE_SOAK_DURATION="$${APEXCODE_SOAK_DURATION:-30s}" go test -v -race $(APP_GO_TAGS) -run TestEightThreadStreamingSoak ./internal/shell

app-dev: app-build
	APEXCODE_CEF_DIR="$$(sh scripts/fetch-cef.sh)" ./bin/apexcode

# Platform installer packaging targets (Go + CEF C-API).
app-package-darwin: app-frontend cef-helper remote-helpers
	@set -e; \
	if [ "$$(uname -s)" != "Darwin" ]; then \
		echo "app-package-darwin requires a macOS Apple Silicon (arm64) host (codesign, hdiutil)" >&2; exit 1; \
	fi; \
	if [ "$$(uname -m)" != "arm64" ]; then \
		echo "app-package-darwin requires Apple Silicon (M-series, arm64); Intel Macs are not supported" >&2; exit 1; \
	fi; \
	CEF_DIR="$$(sh scripts/fetch-cef.sh)"; \
	(cd app && mkdir -p bin && CEF_DIR="$$CEF_DIR" $(APP_CEF_ENV) go build -tags "production,cef" -trimpath -ldflags="-w -s" -o bin/apexcode .); \
	rm -rf app/bin/ApexCode.app; \
	$(call bundle_cef_darwin,app/bin/ApexCode.app,ApexCode,dev.apex.apexcode,app/bin/apexcode,app/build/darwin/Info.plist,0); \
	STAGE="$$(mktemp -d)"; \
	trap 'rm -rf "$$STAGE"' EXIT; \
	cp -R app/bin/ApexCode.app "$$STAGE/ApexCode.app" && ln -s /Applications "$$STAGE/Applications"; \
	hdiutil create -volname "ApexCode" -srcfolder "$$STAGE" -ov -format UDZO app/bin/ApexCode-darwin-arm64.dmg

app-package-linux: app-frontend cef-helper remote-helpers
	@set -e; \
	SDK="$$(sh scripts/fetch-cef.sh)"; \
	mkdir -p dist/linux; \
	(cd app && CEF_DIR="$$SDK" CGO_ENABLED=1 CGO_CFLAGS="-I$$SDK" go build -tags "production,cef" -trimpath -ldflags="-w -s" -o ../dist/linux/apexcode .); \
	cp bin/apexcode-helper dist/linux/apexcode-helper; \
	if [ -d bin/helpers ]; then mkdir -p dist/linux/helpers && cp bin/helpers/* dist/linux/helpers/; fi; \
	cp -R "$$SDK/Release/"* dist/linux/; \
	cp -R "$$SDK/Resources/"* dist/linux/

app-package-windows:
	@set -e; \
	if command -v pwsh >/dev/null 2>&1; then \
		pwsh -NoProfile -ExecutionPolicy Bypass -File scripts/build-apexcode-windows.ps1 -Channel active -OutDir dist/windows -RemoteHelperVersion "$(REMOTE_HELPER_VERSION)" $(if $(filter-out file undefined default,$(origin CEF_DIR)),-CefDir "$(CEF_DIR)"); \
	elif command -v powershell.exe >/dev/null 2>&1; then \
		powershell.exe -NoProfile -ExecutionPolicy Bypass -File scripts/build-apexcode-windows.ps1 -Channel active -OutDir dist/windows -RemoteHelperVersion "$(REMOTE_HELPER_VERSION)" $(if $(filter-out file undefined default,$(origin CEF_DIR)),-CefDir "$(CEF_DIR)"); \
	else \
		$(MAKE) app-frontend cef-helper remote-helpers; \
		SDK="$$(sh scripts/fetch-cef.sh)"; \
		CC_BIN="$${CC:-gcc}"; \
		command -v "$$CC_BIN" >/dev/null 2>&1 || CC_BIN=clang; \
		command -v "$$CC_BIN" >/dev/null 2>&1 || CC_BIN=cc; \
		mkdir -p dist/windows; \
		"$$CC_BIN" -O2 -shared -DCEFHOST_BUILD_DLL -I"$$SDK" app/internal/cefhost/bridge.c app/internal/cefhost/platform_windows.c -o dist/windows/apexcode-cef.dll -luser32 -lole32 -luuid -lws2_32 -lshell32 -ldwmapi -lgdi32; \
		(cd app && CGO_ENABLED=0 GOWORK= go build -tags "production,cef" -trimpath -ldflags="-w -s -H=windowsgui" -o ../dist/windows/ApexCode.exe .); \
		cp bin/apexcode-helper.exe dist/windows/apexcode-helper.exe; \
		if [ -d bin/helpers ]; then mkdir -p dist/windows/helpers && cp bin/helpers/* dist/windows/helpers/; fi; \
		for f in "$$SDK/Release/"*.dll "$$SDK/Release/"*.bin "$$SDK/Release/"*.dat "$$SDK/Release/"*.json; do \
			[ -f "$$f" ] || continue; \
			case "$$(basename "$$f")" in libcef_dll_wrapper*) continue ;; esac; \
			cp "$$f" dist/windows/; \
		done; \
		cp -R "$$SDK/Resources/"* dist/windows/; \
		if [ -f app/build/windows/icon.ico ]; then cp app/build/windows/icon.ico dist/windows/icon.ico; fi; \
	fi
