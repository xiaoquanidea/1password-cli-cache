INSTALL_DIR ?= $(HOME)/.local/bin
APP_INSTALL_DIR ?= /Applications
BINARY := 1password-cli-cache
APP_NAME := 1Password CLI Cache.app
APP_EXEC := 1PasswordCLICache

.PHONY: build test verify-e2e verify-all install uninstall build-app install-app uninstall-app install-all clean

build:
	@mkdir -p bin
	go build -trimpath -o bin/$(BINARY) ./cmd/1password-cli-cache

test:
	go test -race -v ./...

verify-e2e: build
	@TMP_SNAP=$$(mktemp -d /tmp/op-contract-XXXXXX); \
	OP_CACHE_BIN="$$(pwd)/bin/$(BINARY)" OP_VERIFY_EXPORT_DIR="$$TMP_SNAP" python3 scripts/verify_e2e.py && \
	swiftc -parse-as-library -framework AppKit -framework Combine -framework ServiceManagement -framework UserNotifications \
		macos/Sources/Localization.swift macos/Sources/CacheService.swift scripts/verify_swift_contract.swift -o "$$TMP_SNAP/verify_swift_contract" && \
	"$$TMP_SNAP/verify_swift_contract" "$$TMP_SNAP"; \
	RC=$$?; rm -rf "$$TMP_SNAP"; exit $$RC

verify-all: test verify-e2e

install: build
	@mkdir -p "$(INSTALL_DIR)"
	cp bin/$(BINARY) "$(INSTALL_DIR)/$(BINARY).tmp"
	chmod 0755 "$(INSTALL_DIR)/$(BINARY).tmp"
	mv -f "$(INSTALL_DIR)/$(BINARY).tmp" "$(INSTALL_DIR)/$(BINARY)"
	ln -sfn "$(INSTALL_DIR)/$(BINARY)" "$(INSTALL_DIR)/op"
	@if pgrep -f "$(BINARY) daemon" >/dev/null 2>&1; then \
		"$(INSTALL_DIR)/$(BINARY)" restart >/dev/null 2>&1 || true; \
	fi
	@echo "Installed $(INSTALL_DIR)/$(BINARY) and symlink $(INSTALL_DIR)/op"

uninstall:
	-"$(INSTALL_DIR)/$(BINARY)" stop 2>/dev/null || true
	-"$(INSTALL_DIR)/$(BINARY)" ssh-agent restore 2>/dev/null || true
	rm -f "$(INSTALL_DIR)/op" "$(INSTALL_DIR)/$(BINARY)"
	@echo "Removed $(INSTALL_DIR)/op and $(INSTALL_DIR)/$(BINARY)"

build-app:
	@rm -rf "bin/$(APP_NAME)"
	@mkdir -p "bin/$(APP_NAME)/Contents/MacOS" "bin/$(APP_NAME)/Contents/Resources"
	@touch bin/.metadata_never_index
	cp macos/Info.plist "bin/$(APP_NAME)/Contents/Info.plist"
	cp macos/Resources/AppIcon.icns "bin/$(APP_NAME)/Contents/Resources/AppIcon.icns"
	swiftc -O -parse-as-library -target $$(uname -m)-apple-macosx13.0 \
		-framework SwiftUI -framework AppKit -framework Combine -framework ServiceManagement -framework Charts -framework UserNotifications \
		macos/Sources/Localization.swift \
		macos/Sources/CacheService.swift \
		macos/Sources/DashboardView.swift \
		macos/Sources/PopoverView.swift \
		macos/Sources/AppMain.swift \
		-o "bin/$(APP_NAME)/Contents/MacOS/$(APP_EXEC)"
	codesign --force --deep --sign - "bin/$(APP_NAME)"
	@echo "Built bin/$(APP_NAME)"

install-app: build-app
	@set -euo pipefail; \
	WAS_RUNNING=0; \
	if pgrep -x "$(APP_EXEC)" >/dev/null 2>&1; then \
		WAS_RUNNING=1; \
		pkill -x "$(APP_EXEC)" 2>/dev/null || true; \
		for i in 1 2 3 4 5 6 7 8 9 10; do \
			pgrep -x "$(APP_EXEC)" >/dev/null 2>&1 || break; \
			sleep 0.1; \
		done; \
		if pgrep -x "$(APP_EXEC)" >/dev/null 2>&1; then \
			pkill -9 -x "$(APP_EXEC)" 2>/dev/null || true; \
			sleep 0.1; \
		fi; \
	fi; \
	rm -rf "$(APP_INSTALL_DIR)/$(APP_NAME).tmp" "$(APP_INSTALL_DIR)/$(APP_NAME).old"; \
	ditto "bin/$(APP_NAME)" "$(APP_INSTALL_DIR)/$(APP_NAME).tmp"; \
	codesign --force --deep --sign - "$(APP_INSTALL_DIR)/$(APP_NAME).tmp"; \
	if [ -d "$(APP_INSTALL_DIR)/$(APP_NAME)" ]; then \
		mv "$(APP_INSTALL_DIR)/$(APP_NAME)" "$(APP_INSTALL_DIR)/$(APP_NAME).old"; \
	fi; \
	mv "$(APP_INSTALL_DIR)/$(APP_NAME).tmp" "$(APP_INSTALL_DIR)/$(APP_NAME)"; \
	rm -rf "$(APP_INSTALL_DIR)/$(APP_NAME).old" "bin/$(APP_NAME)"; \
	touch "$(APP_INSTALL_DIR)/$(APP_NAME)"; \
	if [ "$$WAS_RUNNING" = "1" ]; then open -a "$(APP_INSTALL_DIR)/$(APP_NAME)"; fi
	@echo "Installed $(APP_INSTALL_DIR)/$(APP_NAME)"

uninstall-app:
	-"$(INSTALL_DIR)/$(BINARY)" ssh-agent restore 2>/dev/null || true
	-pkill -x "$(APP_EXEC)" 2>/dev/null || true
	rm -f "$(HOME)/Library/LaunchAgents/com.xiaoquanidea.1password-cli-cache.app.plist"
	rm -rf "$(APP_INSTALL_DIR)/$(APP_NAME)"
	@echo "Removed $(APP_INSTALL_DIR)/$(APP_NAME)"

install-all: install install-app

clean:
	rm -rf bin
