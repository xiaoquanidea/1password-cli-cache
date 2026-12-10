cask "1password-cli-cache" do
  version "0.9.2"
  sha256 "b5dbdaf8fbf1ed7cc4b39a36f5d07ab0ed9b609b62c66300879c470275337b91"

  url "https://github.com/xiaoquanidea/1password-cli-cache/releases/download/v#{version}/1Password-CLI-Cache-#{version}-darwin-universal.zip"
  name "1Password CLI Cache"
  desc "Pure in-memory AES-256-GCM cache for 1Password CLI (op) & SSH Agent with native macOS App"
  homepage "https://github.com/xiaoquanidea/1password-cli-cache"

  depends_on macos: :ventura

  app "1Password CLI Cache.app"
  binary "1password-cli-cache"

  postflight do
    system_command "/usr/bin/xattr",
                   args:         ["-dr", "com.apple.quarantine", "#{appdir}/1Password CLI Cache.app", "#{staged_path}"],
                   must_succeed: false
    system_command "#{HOMEBREW_PREFIX}/bin/1password-cli-cache",
                   args:         ["shim", "install", "--shell"],
                   must_succeed: false
  end

  uninstall_preflight do
    if File.executable?("#{HOMEBREW_PREFIX}/bin/1password-cli-cache")
      system_command "#{HOMEBREW_PREFIX}/bin/1password-cli-cache",
                     args:         ["stop"],
                     must_succeed: false
      system_command "#{HOMEBREW_PREFIX}/bin/1password-cli-cache",
                     args:         ["ssh-agent", "restore"],
                     must_succeed: false
      system_command "#{HOMEBREW_PREFIX}/bin/1password-cli-cache",
                     args:         ["shim", "uninstall", "--shell"],
                     must_succeed: false
    end
  end

  uninstall quit: "com.xiaoquanidea.1password-cli-cache"

  caveats <<~EOS
    The transparent `~/.local/bin/op` shim and shell PATH have been configured automatically.
    Open a new terminal (or run `exec $SHELL`), then launch the App:
      open -a "1Password CLI Cache"

    Verify setup anytime:
      1password-cli-cache doctor
  EOS

  zap trash: [
    "~/.config/1password-cli-cache",
    "~/Library/Caches/op-cache",
    "~/Library/LaunchAgents/com.xiaoquanidea.1password-cli-cache.app.plist",
  ]
end
