SHELL := /usr/bin/env bash

SIM_DEST ?= generic/platform=iOS Simulator
DEVICE_DEST ?= generic/platform=iOS
SCHEME ?= Mochy
PROJECT ?= Mochy.xcodeproj
DERIVED_DATA_PATH ?=

.PHONY: generate test-core build-sim test-ui verify verify-guard verify-core verify-build-sim verify-build-device clean

generate:
	xcodegen generate --spec project.yml

test-core: verify-core

build-sim: verify-build-sim

test-ui:
	@set -euo pipefail; \
	UI_SIM_DEST="$(SIM_DEST)"; \
	if [[ "$$UI_SIM_DEST" == generic/* ]]; then \
		udid=$$(xcrun simctl list devices available -j | python3 -c 'import json, re, sys; data = json.load(sys.stdin); cands = [(d.get("state") == "Booted", ver, "iPhone" in (d.get("deviceTypeIdentifier", "") + " " + d.get("name", "")), d.get("name", ""), d["udid"]) for rt, devs in data.get("devices", {}).items() for m in [re.match(r".*\.SimRuntime\.iOS-([0-9]+(?:-[0-9]+)*)$$", rt)] if m for ver in [tuple(int(x) for x in m.group(1).split("-"))] if ver[0] >= 26 for d in devs if d.get("isAvailable", False) and ("iPhone" in (d.get("deviceTypeIdentifier", "") + " " + d.get("name", "")) or "iPad" in (d.get("deviceTypeIdentifier", "") + " " + d.get("name", "")))]; cands.sort(reverse=True); print(cands[0][4] if cands else "")'); \
		if [ -z "$$udid" ]; then \
			echo "error: no available iPhone or iPad iOS >= 26 Simulator found (project.yml requires deploymentTarget 26.0); install an iOS 26+ Simulator runtime or pass SIM_DEST='platform=iOS Simulator,id=<UDID>'" >&2; \
			exit 1; \
		fi; \
		UI_SIM_DEST="platform=iOS Simulator,id=$$udid"; \
		echo "test-ui: auto-selected simulator destination: $$UI_SIM_DEST"; \
	fi; \
	own_dd=0; \
	if [ -n "$(DERIVED_DATA_PATH)" ]; then \
		dd="$(DERIVED_DATA_PATH)"; \
		mkdir -p "$$dd"; \
	else \
		dd=$$(mktemp -d "$${TMPDIR:-/tmp}/mochy-ios-ui-dd.XXXXXX"); \
		own_dd=1; \
	fi; \
	gen=0; \
	cleanup() { \
		if [ "$$own_dd" -eq 1 ]; then rm -rf "$$dd"; fi; \
		if [ "$$gen" -eq 1 ]; then rm -rf "$(PROJECT)"; fi; \
	}; \
	trap cleanup EXIT; \
	if [ ! -d "$(PROJECT)" ]; then xcodegen generate --spec project.yml; gen=1; fi; \
	xcodebuild build-for-testing \
		-project "$(PROJECT)" \
		-scheme "$(SCHEME)" \
		-destination "$$UI_SIM_DEST" \
		-derivedDataPath "$$dd" \
		CODE_SIGNING_ALLOWED=NO; \
	xcodebuild test-without-building \
		-project "$(PROJECT)" \
		-scheme "$(SCHEME)" \
		-destination "$$UI_SIM_DEST" \
		-derivedDataPath "$$dd" \
		CODE_SIGNING_ALLOWED=NO

verify: verify-guard verify-core verify-build-sim

verify-guard:
	bash scripts/guard/shape.sh
	bash scripts/guard/ratchet.sh

verify-core:
	cd Packages/MochyCore && swift test -Xswiftc -warnings-as-errors

verify-build-sim:
	@set -euo pipefail; \
	dd=$$(mktemp -d "$${TMPDIR:-/tmp}/mochy-ios-sim-dd.XXXXXX"); \
	gen=0; \
	cleanup() { rm -rf "$$dd"; if [ "$$gen" -eq 1 ]; then rm -rf "$(PROJECT)"; fi; }; \
	trap cleanup EXIT; \
	if [ ! -d "$(PROJECT)" ]; then xcodegen generate --spec project.yml; gen=1; fi; \
	xcodebuild build-for-testing \
		-project "$(PROJECT)" \
		-scheme "$(SCHEME)" \
		-destination '$(SIM_DEST)' \
		-derivedDataPath "$$dd" \
		CODE_SIGNING_ALLOWED=NO

verify-build-device:
	@set -euo pipefail; \
	dd=$$(mktemp -d "$${TMPDIR:-/tmp}/mochy-ios-dev-dd.XXXXXX"); \
	gen=0; \
	cleanup() { rm -rf "$$dd"; if [ "$$gen" -eq 1 ]; then rm -rf "$(PROJECT)"; fi; }; \
	trap cleanup EXIT; \
	if [ ! -d "$(PROJECT)" ]; then xcodegen generate --spec project.yml; gen=1; fi; \
	xcodebuild build \
		-project "$(PROJECT)" \
		-scheme "$(SCHEME)" \
		-configuration Release \
		-destination '$(DEVICE_DEST)' \
		-derivedDataPath "$$dd" \
		CODE_SIGNING_ALLOWED=NO \
		CODE_SIGNING_REQUIRED=NO \
		CODE_SIGN_IDENTITY=""

clean:
	rm -rf $(PROJECT) Packages/MochyCore/.build App/Info.plist LiveActivity/Info.plist ShareExtension/Info.plist UITests/Info.plist
