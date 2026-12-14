INSTALL_DIR ?= $(HOME)/.local/bin
APP_INSTALL_DIR ?= /Applications
BINARY := 1password-cli-cache
APP_NAME := 1Password CLI Cache.app
APP_EXEC := 1PasswordCLICache

.PHONY: build test verify-e2e verify-all install-hooks install uninstall build-app install-app uninstall-app install-all clean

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

install-hooks:
	chmod +x .githooks/pre-commit .githooks/pre-push .agents/hooks/guard-workflow.sh scripts/test_workflow_hooks.sh
	git config core.hooksPath .githooks
	@echo "Configured git hooks path -> .githooks"

install: build
	@mkdir -p "$(INSTALL_DIR)" "$(HOME)/.local/share/1password-cli-cache/bin"
	cp bin/$(BINARY) "$(INSTALL_DIR)/$(BINARY).tmp"
	chmod 0755 "$(INSTALL_DIR)/$(BINARY).tmp"
	mv -f "$(INSTALL_DIR)/$(BINARY).tmp" "$(INSTALL_DIR)/$(BINARY)"
	ln -sfn "$(INSTALL_DIR)/$(BINARY)" "$(HOME)/.local/share/1password-cli-cache/bin/op"
	@if [ -L "$(INSTALL_DIR)/op" ] && readlink "$(INSTALL_DIR)/op" | grep -q "1password-cli-cache"; then \
		rm -f "$(INSTALL_DIR)/op"; \
	fi
	@if pgrep -f "$(BINARY) daemon" >/dev/null 2>&1; then \
		"$(INSTALL_DIR)/$(BINARY)" restart >/dev/null 2>&1 || true; \
	fi
	@echo "Installed $(INSTALL_DIR)/$(BINARY) and dedicated shim $(HOME)/.local/share/1password-cli-cache/bin/op"

uninstall:
	-"$(INSTALL_DIR)/$(BINARY)" stop 2>/dev/null || true
	-"$(INSTALL_DIR)/$(BINARY)" ssh-agent restore 2>/dev/null || true
	-"$(INSTALL_DIR)/$(BINARY)" shim uninstall --shell 2>/dev/null || true
	@if [ -L "$(INSTALL_DIR)/op" ] && readlink "$(INSTALL_DIR)/op" | grep -q "1password-cli-cache"; then \
		rm -f "$(INSTALL_DIR)/op"; \
	fi
	rm -f "$(HOME)/.local/share/1password-cli-cache/bin/op" "$(HOME)/.local/share/1password-cli-cache/bin/.DS_Store" "$(HOME)/.local/share/1password-cli-cache/env.zsh" "$(HOME)/.local/share/1password-cli-cache/env.sh" "$(HOME)/.local/share/1password-cli-cache/.DS_Store" "$(INSTALL_DIR)/$(BINARY)"
	@rmdir "$(HOME)/.local/share/1password-cli-cache/bin" "$(HOME)/.local/share/1password-cli-cache" 2>/dev/null || true
	@echo "Removed dedicated shim and $(INSTALL_DIR)/$(BINARY)"

build-app:
	@SDK_PATH=$$(xcrun --show-sdk-path 2>/dev/null || true); \
	PLATFORM_PATH=$$(xcrun --show-sdk-platform-path 2>/dev/null || true); \
	DEV_DIR=$$(xcode-select -p 2>/dev/null || true); \
	NEEDS_SWIFTUI_MACROS=0; \
	if [ -n "$$SDK_PATH" ] && { \
		grep -qs 'StateMacro\|SwiftUIMacros' "$$SDK_PATH/System/Library/Frameworks/SwiftUICore.framework/Versions/Current/Modules/SwiftUICore.swiftmodule/"*.swiftinterface 2>/dev/null || \
		grep -qs 'StateMacro\|SwiftUIMacros' "$$SDK_PATH/System/Library/Frameworks/SwiftUI.framework/Versions/Current/Modules/SwiftUI.swiftmodule/"*.swiftinterface 2>/dev/null; \
	}; then \
		NEEDS_SWIFTUI_MACROS=1; \
	fi; \
	HAS_SWIFTUI_MACROS=0; \
	if { [ -n "$$PLATFORM_PATH" ] && [ -f "$$PLATFORM_PATH/Developer/usr/lib/swift/host/plugins/libSwiftUIMacros.dylib" ]; } || \
	   { [ -n "$$DEV_DIR" ] && [ -f "$$DEV_DIR/Platforms/MacOSX.platform/Developer/usr/lib/swift/host/plugins/libSwiftUIMacros.dylib" ]; } || \
	   { [ -n "$$DEV_DIR" ] && [ -f "$$DEV_DIR/usr/lib/swift/host/plugins/libSwiftUIMacros.dylib" ]; }; then \
		HAS_SWIFTUI_MACROS=1; \
	fi; \
	if [ "$$NEEDS_SWIFTUI_MACROS" = "1" ] && [ "$$HAS_SWIFTUI_MACROS" = "0" ]; then \
		echo "Error: Building the SwiftUI macOS App with active SDK ($$SDK_PATH) requires full Xcode (libSwiftUIMacros.dylib is not included in Command Line Tools)." >&2; \
		echo "错误：使用当前 macOS SDK 编译 SwiftUI App 需要完整版 Xcode（Command Line Tools 未包含 SwiftUIMacros 插件）。" >&2; \
		echo "" >&2; \
		if [ -f "/Applications/Xcode.app/Contents/Developer/Platforms/MacOSX.platform/Developer/usr/lib/swift/host/plugins/libSwiftUIMacros.dylib" ]; then \
			echo "  Xcode.app is installed — select it or pass DEVELOPER_DIR / 检测到已安装 Xcode，请切换后重试：" >&2; \
			echo "    sudo xcode-select -s /Applications/Xcode.app/Contents/Developer && make install-all" >&2; \
			echo "    # or / 或单次指定：DEVELOPER_DIR=/Applications/Xcode.app/Contents/Developer make install-all" >&2; \
		else \
			echo "  Options / 可选方案：" >&2; \
			echo "    1. Install prebuilt Universal App + CLI via Homebrew Cask (recommended, no Xcode needed / 推荐，无需 Xcode)：" >&2; \
			echo "         brew tap xiaoquanidea/1password-cli-cache https://github.com/xiaoquanidea/1password-cli-cache && (brew trust --cask xiaoquanidea/1password-cli-cache/1password-cli-cache 2>/dev/null || true) && brew install --cask xiaoquanidea/1password-cli-cache/1password-cli-cache" >&2; \
			echo "    2. Build & install CLI only (works with Command Line Tools / 仅编译安装 CLI，CLT 即可)：" >&2; \
			echo "         make install" >&2; \
			echo "    3. Install full Xcode from the App Store, then select it / 安装完整 Xcode 后切换：" >&2; \
			echo "         sudo xcode-select -s /Applications/Xcode.app/Contents/Developer && make install-all" >&2; \
		fi; \
		exit 1; \
	fi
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
