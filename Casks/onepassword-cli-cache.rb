cask "onepassword-cli-cache" do
  version "0.8.0"
  sha256 :no_check

  url "https://github.com/xiaoquanidea/1password-cli-cache/releases/download/v#{version}/1Password-CLI-Cache-#{version}-darwin-universal.zip"
  name "1Password CLI Cache"
  desc "Native macOS dashboard and menu bar app for onepassword-cli-cache"
  homepage "https://github.com/xiaoquanidea/1password-cli-cache"

  depends_on macos: ">= :ventura"
  depends_on formula: "xiaoquanidea/1password-cli-cache/onepassword-cli-cache"

  app "1Password CLI Cache.app"

  caveats <<~EOS
    1Password CLI Cache.app is ad-hoc signed. If macOS Gatekeeper blocks first launch, run:
      xattr -dr com.apple.quarantine "/Applications/1Password CLI Cache.app"
    or install with:
      brew install --cask --no-quarantine xiaoquanidea/1password-cli-cache/onepassword-cli-cache
  EOS

  zap trash: [
    "~/Library/Caches/op-cache",
    "~/Library/LaunchAgents/com.xiaoquanidea.onepassword-cli-cache.app.plist",
  ]
end
