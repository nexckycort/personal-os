# Shared helpers for the hooks. Sourced, not executed.

# Go from PATH, or the version pinned in .mise.toml.
if ! command -v go >/dev/null 2>&1; then
  for candidate in "$HOME"/.local/share/mise/installs/go/*/bin; do
    [[ -x $candidate/go ]] && PATH="$candidate:$PATH"
  done
  export PATH
fi

# Same golangci-lint version as the Makefile and CI.
GOLANGCI_VERSION=v2.15.0
golangci() {
  go run "github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$GOLANGCI_VERSION" "$@"
}

# staged_files <pathspec...>: NUL-separated added/copied/modified paths.
staged_files() {
  git diff --cached --name-only --no-renames --diff-filter=ACM -z -- "$@"
}
