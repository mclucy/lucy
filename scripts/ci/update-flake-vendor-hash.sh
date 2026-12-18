#!/usr/bin/env bash
set -euo pipefail

# Rewrites flake.nix's vendorHash when the recorded hash no longer matches
# go.mod/go.sum. A current hash leaves flake.nix untouched.

current="$(sed -n -E 's/^[[:space:]]*vendorHash = "([^"]+)";.*$/\1/p' flake.nix | head -n 1)"
if [ -z "$current" ]; then
  printf 'update-flake-vendor-hash: flake.nix has no vendorHash\n' >&2
  exit 1
fi

log="$(mktemp)"
tmp="$(mktemp)"
trap 'rm -f "$log" "$tmp"' EXIT

if nix build .#default --no-link --log-format raw >"$log" 2>&1; then
  printf 'Flake vendorHash is up to date.\n'
  if [ -n "${GITHUB_OUTPUT:-}" ]; then
    echo "updated=false" >> "$GITHUB_OUTPUT"
  fi
  exit 0
fi

got="$(sed -n -E 's/.*got:[[:space:]]*(sha256-[A-Za-z0-9+/=]+).*/\1/p' "$log" | head -n 1)"
if [ -z "$got" ] || [ "$got" = "$current" ]; then
  cat "$log" >&2
  exit 1
fi

OLD_HASH="$current" NEW_HASH="$got" awk '
  {
    needle = "vendorHash = \"" ENVIRON["OLD_HASH"] "\""
    pos = index($0, needle)
    if (pos) {
      print substr($0, 1, pos - 1) "vendorHash = \"" ENVIRON["NEW_HASH"] "\"" substr($0, pos + length(needle))
      replaced = 1
      next
    }
    print
  }
  END { if (!replaced) exit 1 }
' flake.nix >"$tmp"
cat "$tmp" > flake.nix

printf 'Updated flake.nix vendorHash: %s -> %s\n' "$current" "$got"
if [ -n "${GITHUB_OUTPUT:-}" ]; then
  echo "updated=true" >> "$GITHUB_OUTPUT"
fi
