cask "1password-cli-cache" do
  version "0.9.10"
  sha256 "deb0970001ce489f3ea58fa06b529dd4e5e18675cb7aabc83b3d10930f3ead55"

  url "https://github.com/xiaoquanidea/1password-cli-cache/releases/download/v#{version}/1Password-CLI-Cache-#{version}-darwin-universal.zip"
  name "1Password CLI Cache"
  desc "Pure in-memory AES-256-GCM cache for 1Password CLI (op) & SSH Agent with native macOS App"
  homepage "https://github.com/xiaoquanidea/1password-cli-cache"

  depends_on macos: :ventura

  app "1Password CLI Cache.app"
  binary "1password-cli-cache"

  postflight_steps do
    run "/usr/bin/xattr",
        args:         ["-dr", "com.apple.quarantine", "{{appdir}}/1Password CLI Cache.app", "{{staged_path}}"],
        must_succeed: false
    mkdir_p ".local/share/1password-cli-cache/bin", base: :home
    symlink "bin/1password-cli-cache", ".local/share/1password-cli-cache/bin/op",
            source_base: :homebrew_prefix,
            target_base: :home,
            overwrite:   true
    remove ".local/bin/op", base: :home, symlink_target_contains: "1password-cli-cache"
    run "bin/1password-cli-cache",
        base:           :homebrew_prefix,
        args:           ["shim", "install", "--shell"],
        must_succeed:   false,
        writable_paths: [
          "~/.local",
          "~/.zshenv",
          "~/.zprofile",
          "~/.zshrc",
          "~/.bashrc",
          "~/.bash_profile",
          "~/.bash_login",
          "~/.profile",
          "~/.config/1password-cli-cache",
          "~/Library/Caches/op-cache",
        ]
  end

  uninstall_preflight_steps do
    if_path_exists "bin/1password-cli-cache", base: :homebrew_prefix do
      run "bin/1password-cli-cache",
          base:           :homebrew_prefix,
          args:           ["stop"],
          must_succeed:   false,
          writable_paths: ["~/Library/Caches/op-cache", "~/.config/1password-cli-cache", "~/.ssh"]
      run "bin/1password-cli-cache",
          base:           :homebrew_prefix,
          args:           ["ssh-agent", "restore"],
          must_succeed:   false,
          writable_paths: ["~/Library/Caches/op-cache", "~/.config/1password-cli-cache", "~/.ssh"]
      run "bin/1password-cli-cache",
          base:           :homebrew_prefix,
          args:           ["shim", "uninstall", "--shell"],
          must_succeed:   false,
          writable_paths: [
            "~/.local",
            "~/.zshenv",
            "~/.zprofile",
            "~/.zshrc",
            "~/.bashrc",
            "~/.bash_profile",
            "~/.bash_login",
            "~/.profile",
          ]
    end
    remove ".local/share/1password-cli-cache/bin/op", base: :home, symlink_target_contains: "1password-cli-cache"
    remove ".local/bin/op", base: :home, symlink_target_contains: "1password-cli-cache"
  end

  uninstall quit:      "com.xiaoquanidea.1password-cli-cache",
            launchctl: "com.xiaoquanidea.1password-cli-cache.daemon"

  caveats <<~EOS
    The dedicated `~/.local/share/1password-cli-cache/bin/op` shim and minimal shell env hooks have been installed.
    Open a new terminal (or run `exec $SHELL`), then launch the App:
      open -a "1Password CLI Cache"

    Verify all shells & SSH routing anytime:
      1password-cli-cache doctor
  EOS

  zap trash: [
    "~/.config/1password-cli-cache",
    "~/.local/share/1password-cli-cache",
    "~/Library/Caches/op-cache",
    "~/Library/LaunchAgents/com.xiaoquanidea.1password-cli-cache.app.plist",
    "~/Library/Preferences/com.xiaoquanidea.1password-cli-cache.plist",
  ]
end
