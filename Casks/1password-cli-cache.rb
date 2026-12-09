cask "1password-cli-cache" do
  version "0.8.1"
  sha256 "3f3023f419b2e5c0cfbb4d24b0e81925948a08fc3f10403b180be92db76b9dad"

  url "https://github.com/xiaoquanidea/1password-cli-cache/releases/download/v#{version}/1Password-CLI-Cache-#{version}-darwin-universal.zip"
  name "1Password CLI Cache"
  desc "Pure in-memory AES-256-GCM read-through cache for 1Password CLI (op) and native macOS App"
  homepage "https://github.com/xiaoquanidea/1password-cli-cache"

  depends_on macos: :ventura

  app "1Password CLI Cache.app"
  binary "1password-cli-cache"

  caveats <<~EOS
    To transparently intercept `op` without conflicting with Homebrew's official 1password-cli:
      1password-cli-cache shim install

    Ensure ~/.local/bin precedes Homebrew in your PATH (~/.zshrc):
      export PATH="$HOME/.local/bin:$PATH"

    1Password CLI Cache.app is ad-hoc signed. If macOS Gatekeeper blocks first launch, run:
      xattr -dr com.apple.quarantine "/Applications/1Password CLI Cache.app"
    or install with:
      brew install --cask --no-quarantine xiaoquanidea/1password-cli-cache/1password-cli-cache
  EOS

  zap trash: [
    "~/.config/1password-cli-cache",
    "~/Library/Caches/op-cache",
    "~/Library/LaunchAgents/com.xiaoquanidea.1password-cli-cache.app.plist",
  ]
end
