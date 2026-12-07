#!/usr/bin/env bash
# Personal OS installer.
#
#   curl -fsSL https://raw.githubusercontent.com/nexckycort/personal-os/main/install.sh | bash
#
# Downloads the `pc` binary for this machine from GitHub Releases, verifies it
# against the release's checksums.txt, installs it to ~/.local/bin and runs
# `pc install` (systemd user units, XDG directories). No root, no sudo, no
# packages; the daemon is not enabled unless you ask (`pc daemon enable`).
#
# Environment:
#   PC_VERSION=v0.1.1     install this release instead of the latest
#   PC_INSTALL_DIR=DIR    binary directory (default ~/.local/bin)
#   PC_NO_SETUP=1         only install the binary; skip `pc install`
#   PC_NO_SYSTEMD=1       run `pc install --no-systemd`
#
# Everything lives inside main(), called on the last line, so a partially
# downloaded script never runs.
set -Eeuo pipefail

REPO=nexckycort/personal-os

say() { printf '\033[1m==>\033[0m %s\n' "$*"; }
die() {
  printf '\033[31merror:\033[0m %s\n' "$*" >&2
  exit 1
}

main() {
  for dependency in curl sha256sum install mktemp uname; do
    command -v "$dependency" >/dev/null 2>&1 || die "required command not found: $dependency"
  done

  [[ $(uname -s) == Linux ]] || die "Personal OS only supports Linux (got $(uname -s))"
  local arch
  case $(uname -m) in
    x86_64 | amd64) arch=amd64 ;;
    aarch64 | arm64) arch=arm64 ;;
    *) die "unsupported architecture: $(uname -m) (releases exist for x86_64 and aarch64)" ;;
  esac

  local tag=${PC_VERSION:-}
  if [[ -z $tag ]]; then
    # The /releases/latest page redirects to /releases/tag/<tag>; this avoids
    # the rate-limited REST API.
    local url
    url=$(curl -fsSLI --retry 3 -o /dev/null -w '%{url_effective}' "https://github.com/$REPO/releases/latest") ||
      die "cannot reach GitHub"
    tag=${url##*/}
  fi
  [[ $tag == v* ]] || tag=v$tag
  [[ $tag =~ ^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$ ]] || die "no release found (got '$tag')"
  local version=${tag#v}
  local asset=pc_${version}_linux_${arch}
  local base=https://github.com/$REPO/releases/download/$tag

  # Global on purpose: the EXIT trap runs after main's locals are gone.
  PC_TMP=$(mktemp -d)
  trap 'rm -rf -- "$PC_TMP"' EXIT
  local tmp=$PC_TMP

  say "Downloading pc $tag (linux/$arch)..."
  curl -fsSL --retry 3 -o "$tmp/$asset" "$base/$asset" || die "download failed: $base/$asset"
  curl -fsSL --retry 3 -o "$tmp/checksums.txt" "$base/checksums.txt" || die "download failed: $base/checksums.txt"

  say "Verifying checksum..."
  grep -qE "^[0-9a-f]{64}  $asset\$" "$tmp/checksums.txt" || die "checksums.txt has no entry for $asset"
  (cd "$tmp" && sha256sum --check --ignore-missing --quiet checksums.txt) || die "checksum mismatch for $asset"

  local dir=${PC_INSTALL_DIR:-$HOME/.local/bin}
  mkdir -p "$dir"
  install -m 0755 "$tmp/$asset" "$dir/pc"
  say "Installed $dir/pc ($("$dir/pc" version 2>/dev/null | head -n1))"

  if [[ -z ${PC_NO_SETUP:-} ]]; then
    local args=(install --yes --prefix "$dir")
    if [[ -n ${PC_NO_SYSTEMD:-} ]] || ! systemctl --user show-environment >/dev/null 2>&1; then
      args+=(--no-systemd)
    fi
    say "Running pc ${args[*]}..."
    # stdin is the piped script under `curl | bash`: never let pc read it.
    "$dir/pc" "${args[@]}" </dev/null
  fi

  # shellcheck disable=SC2016 # $PATH must stay literal in the suggested line
  case ":$PATH:" in
    *":$dir:"*) ;;
    *) printf '\n%s is not in your PATH. Add it, e.g.:\n  echo '\''export PATH="%s:$PATH"'\'' >> ~/.bashrc\n' "$dir" "$dir" ;;
  esac
  printf '\nDone. Update later with: pc upgrade\n'
}

main "$@"
