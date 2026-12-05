#!/bin/sh
# Installs the Lemmego CLI.
#
#   curl -fsSL https://get.lemmego.org | sh
#
# The version is resolved from the latest GitHub release, so this script does
# not need editing when a new version ships. Override it to pin:
#
#   curl -fsSL https://get.lemmego.org | LEMMEGO_VERSION=v0.19.5 sh
#   curl -fsSL https://get.lemmego.org | LEMMEGO_INSTALL_DIR="$HOME/.local/bin" sh
set -eu

REPO="lemmego/lemmego"
BIN_NAME="lemmego"
INSTALL_DIR="${LEMMEGO_INSTALL_DIR:-$HOME/.local/bin}"
TOOLS_DIR="${LEMMEGO_TOOLS_DIR:-$HOME/.local/share/lemmego}"
TOOLS_BIN="$TOOLS_DIR/bin"

OS=$(uname | tr '[:upper:]' '[:lower:]')
ARCH=$(uname -m | sed 's/x86_64/amd64/;s/aarch64/arm64/')

case "$OS" in
    darwin | linux) ;;
    *)
        echo "Unsupported OS: $OS" >&2
        exit 1
        ;;
esac

case "$ARCH" in
    amd64 | arm64) ;;
    *)
        echo "Unsupported architecture: $ARCH" >&2
        exit 1
        ;;
esac

ask_install() {
    tool=$1
    if [ "${LEMMEGO_INSTALL_MISSING_TOOLS:-}" = "1" ]; then
        return 0
    fi
    if [ ! -r /dev/tty ]; then
        echo "$tool is missing. Re-run this installer from a terminal to install it." >&2
        return 1
    fi
    printf "%s is required for Lemmego development. Install the latest version? [y/N] " "$tool" >/dev/tty
    IFS= read -r answer </dev/tty || answer=""
    answer=$(printf '%s' "$answer" | tr '[:upper:]' '[:lower:]')
    case "$answer" in
        y | yes) return 0 ;;
        *) return 1 ;;
    esac
}

sha256_file() {
    if command -v sha256sum >/dev/null 2>&1; then
        sha256sum "$1" | awk '{print $1}'
    elif command -v shasum >/dev/null 2>&1; then
        shasum -a 256 "$1" | awk '{print $1}'
    else
        echo "sha256sum or shasum is required to verify downloaded tools." >&2
        return 1
    fi
}

go_is_supported() {
    command -v go >/dev/null 2>&1 || return 1
    current=$(go env GOVERSION 2>/dev/null || go version | sed 's/.* version //;s/ .*//')
    minor=$(printf '%s\n' "$current" | sed -nE 's/^(devel )?go1\.([0-9]+).*/\2/p')
    [ -n "$minor" ] && [ "$minor" -ge 27 ]
}

verify_sha256() {
    expected=$1
    file=$2
    actual=$(sha256_file "$file")
    if [ -z "$expected" ] || [ "$actual" != "$expected" ]; then
        echo "SHA-256 checksum mismatch for $(basename "$file")." >&2
        return 1
    fi
}

escape_double_quoted() {
    printf '%s' "$1" | sed 's/\\/\\\\/g; s/"/\\"/g; s/\$/\\$/g; s/`/\\`/g'
}

mkdir -p "$TOOLS_DIR" "$TOOLS_BIN"
TMP_TOOLS=$(mktemp -d)
cleanup() {
    [ -z "${TMP_DIR:-}" ] || rm -rf "$TMP_DIR"
    [ -z "${TMP_TOOLS:-}" ] || rm -rf "$TMP_TOOLS"
}
trap cleanup EXIT

if ! go_is_supported; then
    if ask_install Go; then
        echo "Finding the latest stable Go release"
        GO_INDEX=$(curl -fsSL "https://go.dev/dl/?mode=json")
        GO_VERSION=$(printf '%s\n' "$GO_INDEX" | sed -n 's/^[[:space:]]*"version": "\(go[0-9.]*\)",/\1/p' | head -n 1)
        GO_ASSET="$GO_VERSION.$OS-$ARCH.tar.gz"
        GO_SHA=$(printf '%s\n' "$GO_INDEX" | awk -v asset="$GO_ASSET" '
            index($0, "\"filename\": \"" asset "\"") { found = 1; next }
            found && /"sha256":/ { sub(/^.*"sha256": "/, ""); sub(/".*/, ""); print; exit }
        ')
        if [ -z "$GO_VERSION" ] || [ -z "$GO_SHA" ]; then
            echo "Could not find a checksum for the latest Go release ($GO_ASSET)." >&2
            exit 1
        fi
        GO_ARCHIVE="$TMP_TOOLS/$GO_ASSET"
        curl -fL --progress-bar "https://go.dev/dl/$GO_ASSET" -o "$GO_ARCHIVE"
        verify_sha256 "$GO_SHA" "$GO_ARCHIVE"
        mkdir -p "$TMP_TOOLS/go"
        tar -xzf "$GO_ARCHIVE" -C "$TMP_TOOLS/go"
        rm -rf "$TOOLS_DIR/go"
        mv "$TMP_TOOLS/go/go" "$TOOLS_DIR/go"
        PATH="$TOOLS_DIR/go/bin:$PATH"
        export PATH
        echo "Installed Go $GO_VERSION in $TOOLS_DIR/go"
    elif command -v go >/dev/null 2>&1; then
        echo "Go $(go env GOVERSION 2>/dev/null || go version) is older than 1.27; keep it or install a newer version manually."
    else
        echo "Skipping Go installation. Air cannot be installed without Go 1.27 or newer."
    fi
fi

if ! command -v node >/dev/null 2>&1; then
    if ask_install Node.js; then
        echo "Finding the latest stable Node.js release"
        NODE_VERSION=$(curl -fsSL https://nodejs.org/dist/index.json | sed -nE 's/.*"version"[[:space:]]*:[[:space:]]*"(v[0-9]+\.[0-9]+\.[0-9]+)".*/\1/p' | head -n 1)
        case "$OS-$ARCH" in
            linux-amd64) NODE_PLATFORM=linux-x64 ;;
            linux-arm64) NODE_PLATFORM=linux-arm64 ;;
            darwin-amd64) NODE_PLATFORM=darwin-x64 ;;
            darwin-arm64) NODE_PLATFORM=darwin-arm64 ;;
        esac
        NODE_ASSET="node-$NODE_VERSION-$NODE_PLATFORM.tar.gz"
        NODE_BASE="https://nodejs.org/dist/$NODE_VERSION"
        NODE_CHECKSUMS="$TMP_TOOLS/SHASUMS256.txt"
        curl -fsSL "$NODE_BASE/SHASUMS256.txt" -o "$NODE_CHECKSUMS"
        NODE_SHA=$(awk -v asset="$NODE_ASSET" 'index($0, asset) && $NF == asset {print $1; exit}' "$NODE_CHECKSUMS")
        if [ -z "$NODE_VERSION" ] || [ -z "$NODE_SHA" ]; then
            echo "Could not find a checksum for the latest stable Node.js release ($NODE_ASSET)." >&2
            exit 1
        fi
        NODE_ARCHIVE="$TMP_TOOLS/$NODE_ASSET"
        curl -fL --progress-bar "$NODE_BASE/$NODE_ASSET" -o "$NODE_ARCHIVE"
        verify_sha256 "$NODE_SHA" "$NODE_ARCHIVE"
        mkdir -p "$TMP_TOOLS/node"
        tar -xzf "$NODE_ARCHIVE" -C "$TMP_TOOLS/node" --strip-components=1
        rm -rf "$TOOLS_DIR/node"
        mv "$TMP_TOOLS/node" "$TOOLS_DIR/node"
        PATH="$TOOLS_DIR/node/bin:$PATH"
        export PATH
        echo "Installed Node.js $NODE_VERSION in $TOOLS_DIR/node"
    fi
fi

if ! command -v air >/dev/null 2>&1; then
    if go_is_supported; then
        if ask_install Air; then
            echo "Installing the latest Air release with Go"
            GOBIN="$TOOLS_BIN" go install github.com/air-verse/air@latest
            PATH="$TOOLS_BIN:$PATH"
            export PATH
        fi
    else
        echo "Skipping Air installation because Go 1.27 or newer is not available."
    fi
fi

# Persist the user tool directories in common interactive and login shells.
# The CLI itself may still be installed to a caller-selected system directory.
PATH_PREFIX="$INSTALL_DIR:$TOOLS_BIN:$TOOLS_DIR/go/bin:$TOOLS_DIR/node/bin"
PATH="$PATH_PREFIX:$PATH"
export PATH
PATH_LINE="export PATH=\"$(escape_double_quoted "$PATH_PREFIX"):\$PATH\""
SHELL_NAME=$(basename "${SHELL:-sh}")
case "$SHELL_NAME" in
    zsh) PROFILE_1="$HOME/.zprofile"; PROFILE_2=""; PROFILE_3="" ;;
    fish)
        PROFILE_1="$HOME/.config/fish/conf.d/lemmego.fish"
        PATH_LINE="fish_add_path --path \"$(escape_double_quoted "$INSTALL_DIR")\" \"$(escape_double_quoted "$TOOLS_BIN")\" \"$(escape_double_quoted "$TOOLS_DIR/go/bin")\" \"$(escape_double_quoted "$TOOLS_DIR/node/bin")\""
        PROFILE_2=""; PROFILE_3=""
        ;;
    *) PROFILE_1="$HOME/.profile"; PROFILE_2=""; PROFILE_3="" ;;
esac
add_profile_path() {
    profile=$1
    [ -n "$profile" ] || return 0
    mkdir -p "$(dirname "$profile")" 2>/dev/null || return 0
    if ! touch "$profile" 2>/dev/null; then
        return 0
    fi
    if ! grep -F "$PATH_LINE" "$profile" >/dev/null 2>&1; then
        {
            printf '\n# Added by the Lemmego installer\n'
            printf '%s\n' "$PATH_LINE"
        } >>"$profile"
    fi
}
add_profile_path "$PROFILE_1"
add_profile_path "$PROFILE_2"
add_profile_path "$PROFILE_3"

# Follow the /releases/latest redirect rather than parsing the API, so this
# works without jq on a bare system.
VERSION="${LEMMEGO_VERSION:-}"
if [ -z "$VERSION" ]; then
    VERSION=$(curl -fsSLI -o /dev/null -w '%{url_effective}' \
        "https://github.com/$REPO/releases/latest" 2>/dev/null | sed 's#.*/tag/##')
fi

if [ -z "$VERSION" ]; then
    echo "Could not determine the latest version." >&2
    echo "Set LEMMEGO_VERSION to install a specific one, e.g. LEMMEGO_VERSION=v0.19.5" >&2
    exit 1
fi

ASSET="$BIN_NAME-$VERSION-$OS-$ARCH"
BASE_URL="https://github.com/$REPO/releases/download/$VERSION"

TMP_DIR=$(mktemp -d)

echo "Downloading $ASSET"
if ! curl -fL --progress-bar "$BASE_URL/$ASSET" -o "$TMP_DIR/$BIN_NAME"; then
    echo "Download failed: $BASE_URL/$ASSET" >&2
    exit 1
fi

# Verify against the checksum published alongside the binary.
if curl -fsSL "$BASE_URL/$ASSET.md5" -o "$TMP_DIR/checksum" 2>/dev/null; then
    expected=$(tr -d ' \t\r\n' <"$TMP_DIR/checksum")
    if command -v md5sum >/dev/null 2>&1; then
        actual=$(md5sum "$TMP_DIR/$BIN_NAME" | awk '{print $1}')
    elif command -v md5 >/dev/null 2>&1; then
        actual=$(md5 -q "$TMP_DIR/$BIN_NAME")
    else
        actual=""
    fi
    if [ -n "$actual" ] && [ "$actual" != "$expected" ]; then
        echo "Checksum mismatch for $ASSET" >&2
        echo "  expected $expected" >&2
        echo "  actual   $actual" >&2
        exit 1
    fi
fi

chmod +x "$TMP_DIR/$BIN_NAME"

# Elevate only when needed, so the script also works run as root or into a
# directory the user already owns. A directory that does not exist yet is
# judged by its parent, since that is what mkdir has to write into.
writable_target="$INSTALL_DIR"
while [ ! -d "$writable_target" ] && [ "$writable_target" != "/" ] && [ "$writable_target" != "." ]; do
    writable_target=$(dirname "$writable_target")
done

SUDO=""
if [ "$(id -u)" -ne 0 ] && [ ! -w "$writable_target" ] && command -v sudo >/dev/null 2>&1; then
    SUDO="sudo"
fi

echo "Installing to $INSTALL_DIR/$BIN_NAME"
$SUDO mkdir -p "$INSTALL_DIR"
# mv replaces an existing binary, so re-running this upgrades in place.
$SUDO mv -f "$TMP_DIR/$BIN_NAME" "$INSTALL_DIR/$BIN_NAME"
$SUDO chmod +x "$INSTALL_DIR/$BIN_NAME"

echo "Installed $("$INSTALL_DIR/$BIN_NAME" --version 2>/dev/null || echo "$BIN_NAME $VERSION")"
