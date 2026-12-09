class OnepasswordCliCache < Formula
  desc "Pure in-memory AES-256-GCM read-through cache wrapper for 1Password CLI (op)"
  homepage "https://github.com/xiaoquanidea/1password-cli-cache"
  version "0.8.0"
  license "MIT"

  depends_on :macos

  on_arm do
    url "https://github.com/xiaoquanidea/1password-cli-cache/releases/download/v#{version}/onepassword-cli-cache-#{version}-darwin-arm64.tar.gz"
    sha256 :no_check
  end

  on_intel do
    url "https://github.com/xiaoquanidea/1password-cli-cache/releases/download/v#{version}/onepassword-cli-cache-#{version}-darwin-amd64.tar.gz"
    sha256 :no_check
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
