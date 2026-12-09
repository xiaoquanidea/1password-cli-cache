class OnepasswordCliCache < Formula
  desc "Pure in-memory AES-256-GCM read-through cache wrapper for 1Password CLI (op)"
  homepage "https://github.com/xiaoquanidea/1password-cli-cache"
  version "0.8.0"
  license "MIT"

  depends_on :macos

  on_arm do
    url "https://github.com/xiaoquanidea/1password-cli-cache/releases/download/v#{version}/onepassword-cli-cache-#{version}-darwin-arm64.tar.gz"
    sha256 "f09f2da76c5ac71f6d3b4c7fd53b3f6c0684b517e4e4f3203210e6a289925cc4"
  end

  on_intel do
    url "https://github.com/xiaoquanidea/1password-cli-cache/releases/download/v#{version}/onepassword-cli-cache-#{version}-darwin-amd64.tar.gz"
    sha256 "bea4adf3b04c0a9fb6698c0ce0638f7e0ba386caa8df58619115222a222d6f20"
  end

  def install
    bin.install "onepassword-cli-cache"
  end

  def caveats
    <<~EOS
      To transparently intercept `op` without conflicting with Homebrew's official 1password-cli:
        onepassword-cli-cache shim install

      Ensure ~/.local/bin precedes Homebrew in your PATH (~/.zshrc):
        export PATH="$HOME/.local/bin:$PATH"

      Optional macOS Menu Bar & Dashboard App:
        brew install --cask --no-quarantine xiaoquanidea/1password-cli-cache/onepassword-cli-cache

      Verify setup:
        onepassword-cli-cache doctor
    EOS
  end

  test do
    assert_match version.to_s, shell_output("#{bin}/onepassword-cli-cache version")
  end
end
