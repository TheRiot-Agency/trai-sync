#!/bin/sh
# Installs TRAi Sync (trai-sync) on a Mac (or Linux) for the current user. No administrator password.
#   curl -fsSL https://github.com/TheRiot-Agency/trai-sync/releases/latest/download/install.sh | sh
set -eu

repo="TheRiot-Agency/trai-sync"
base="https://github.com/$repo/releases/latest/download"

case "$(uname -s)" in
  Darwin) os=darwin ;;
  Linux) os=linux ;;
  *) echo "TRAi Sync: this computer is not a Mac. On Windows, use install.ps1." >&2; exit 1 ;;
esac
case "$(uname -m)" in
  arm64|aarch64) arch=arm64 ;;
  x86_64|amd64) arch=amd64 ;;
  *) echo "TRAi Sync: this processor ($(uname -m)) is not supported." >&2; exit 1 ;;
esac
name="trai-sync-$os-$arch"

dir="$HOME/.local/bin"
mkdir -p "$dir"
tmp="$(mktemp "${TMPDIR:-/tmp}/trai-sync.XXXXXX")"
trap 'rm -f "$tmp" "$tmp.sums"' EXIT

echo "Downloading $name ..."
curl -fsSL "$base/$name" -o "$tmp"
curl -fsSL "$base/SHA256SUMS" -o "$tmp.sums"

want="$(awk -v n="$name" '$2 == n { print $1 }' "$tmp.sums")"
if command -v shasum >/dev/null 2>&1; then
  got="$(shasum -a 256 "$tmp" | awk '{ print $1 }')"
else
  got="$(sha256sum "$tmp" | awk '{ print $1 }')"
fi
if [ -z "$want" ] || [ "$want" != "$got" ]; then
  echo "TRAi Sync: the download is not correct (check sum). Nothing was installed." >&2
  exit 1
fi

chmod 755 "$tmp"
mv "$tmp" "$dir/trai-sync"
trap - EXIT
rm -f "$tmp.sums"

case ":$PATH:" in
  *":$dir:"*) ;;
  *)
    line='export PATH="$HOME/.local/bin:$PATH"'
    for rc in "$HOME/.zprofile" "$HOME/.bash_profile"; do
      if [ "$rc" = "$HOME/.zprofile" ] || [ -f "$rc" ]; then
        grep -qs '.local/bin' "$rc" || printf '\n# TRAi Sync (trai-sync)\n%s\n' "$line" >> "$rc"
      fi
    done
    echo "Added $dir to your PATH. Open a new Terminal window before you use TRAi Sync."
    ;;
esac

"$dir/trai-sync" version
echo ""
echo "Installed. Next: get a setup code in TRA Work (My Tasks), then run:"
echo "  trai-sync setup <code>"
