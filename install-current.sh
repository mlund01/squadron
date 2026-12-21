#!/usr/bin/env bash
set -euo pipefail

# Squadron Installer
# Usage: curl -fsSL https://raw.githubusercontent.com/mlund01/squadron/main/install-current.sh | bash

REPO="mlund01/squadron"
BINARY="squadron"
INSTALL_DIR="${INSTALL_DIR:-${HOME}/.local/share/squadron/bin}"

BOLD='\033[1m'
DIM='\033[2m'
GREEN='\033[32m'
RED='\033[31m'
YELLOW='\033[33m'
NC='\033[0m'

info()    { echo -e "${DIM}·${NC} $*"; }
success() { echo -e "${GREEN}✓${NC} $*"; }
warn()    { echo -e "${YELLOW}!${NC} $*"; }
error()   { echo -e "${RED}✗${NC} $*" >&2; }

# Detect OS
detect_os() {
  case "$(uname -s)" in
    Darwin) echo "darwin" ;;
    Linux)  echo "linux" ;;
    MINGW*|MSYS*|CYGWIN*) echo "windows" ;;
    *) error "Unsupported OS: $(uname -s)"; exit 1 ;;
  esac
}

# Detect arch
detect_arch() {
  case "$(uname -m)" in
    x86_64|amd64)   echo "amd64" ;;
    arm64|aarch64)   echo "arm64" ;;
    *) error "Unsupported architecture: $(uname -m)"; exit 1 ;;
  esac
}

OS="$(detect_os)"
ARCH="$(detect_arch)"

# Get version
VERSION="${1:-}"
if [ -z "$VERSION" ]; then
  if ! command -v python3 >/dev/null 2>&1 && ! command -v jq >/dev/null 2>&1; then
    error "Install Python 3 or jq to discover the latest release, or pass a version explicitly."
    exit 1
  fi
  PAGE=1
  CANDIDATES=""
  while :; do
    RESPONSE="$(curl -fsSL "https://api.github.com/repos/${REPO}/releases?per_page=100&page=${PAGE}")"
    if command -v python3 >/dev/null 2>&1; then
      PARSED="$(printf '%s' "$RESPONSE" | python3 -c 'import json,re,sys; x=json.load(sys.stdin); assert isinstance(x,list); print(len(x)); [print(r["tag_name"]) for r in x if not r.get("draft") and not r.get("prerelease") and re.fullmatch(r"v1\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)",r.get("tag_name",""))]')"
    else
      PARSED="$(printf '%s' "$RESPONSE" | jq -r 'length, (.[] | select(.draft == false and .prerelease == false and (.tag_name | test("^v1\\.(0|[1-9][0-9]*)\\.(0|[1-9][0-9]*)$"))) | .tag_name)')"
    fi
    COUNT="$(printf '%s\n' "$PARSED" | head -n 1)"
    CANDIDATES="${CANDIDATES}$(printf '%s\n' "$PARSED" | tail -n +2)"$'\n'
    [ "$COUNT" -lt 100 ] && break
    PAGE=$((PAGE + 1))
  done
  VERSION="$(printf '%s' "$CANDIDATES" | sed '/^$/d' | sort -t. -k2,2n -k3,3n | tail -n 1)"
fi
if [ -z "$VERSION" ]; then
  error "No stable release found in the current Squadron channel"
  exit 1
fi
if [[ ! "$VERSION" =~ ^v1\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$ ]]; then
  error "Release ${VERSION} is outside the current Squadron channel"
  exit 1
fi

echo -e "${BOLD}Squadron Installer${NC}"
echo ""
info "OS: ${OS}/${ARCH}"
info "Version: ${VERSION}"
info "Install dir: ${INSTALL_DIR}"
echo ""

# Build download URL
EXT="tar.gz"
[ "$OS" = "windows" ] && EXT="zip"
FILENAME="${BINARY}_${OS}_${ARCH}.${EXT}"
URL="https://github.com/${REPO}/releases/download/${VERSION}/${FILENAME}"

# Download
TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT

info "Downloading ${FILENAME}..."
if ! curl -fsSL "$URL" -o "${TMP}/${FILENAME}"; then
  error "Download failed — check that ${VERSION} exists at ${URL}"
  exit 1
fi

# Verify checksum
CHECKSUMS_URL="https://github.com/${REPO}/releases/download/${VERSION}/checksums.txt"
if curl -fsSL "$CHECKSUMS_URL" -o "${TMP}/checksums.txt" 2>/dev/null; then
  EXPECTED="$(grep "${FILENAME}" "${TMP}/checksums.txt" | awk '{print $1}')"
  if [ -n "$EXPECTED" ]; then
    if command -v sha256sum &>/dev/null; then
      ACTUAL="$(sha256sum "${TMP}/${FILENAME}" | awk '{print $1}')"
    else
      ACTUAL="$(shasum -a 256 "${TMP}/${FILENAME}" | awk '{print $1}')"
    fi
    if [ "$EXPECTED" != "$ACTUAL" ]; then
      error "Checksum mismatch!"
      error "  Expected: ${EXPECTED}"
      error "  Actual:   ${ACTUAL}"
      exit 1
    fi
    success "Checksum verified"
  else
    error "No checksum found for ${FILENAME}"
    exit 1
  fi
else
  error "Could not download checksums"
  exit 1
fi

# Extract
info "Extracting..."
if [ "$EXT" = "zip" ]; then
  unzip -q "${TMP}/${FILENAME}" -d "${TMP}/extracted"
else
  mkdir -p "${TMP}/extracted"
  tar -xzf "${TMP}/${FILENAME}" -C "${TMP}/extracted"
fi

# Install
mkdir -p "$INSTALL_DIR"
mv "${TMP}/extracted/${BINARY}" "${INSTALL_DIR}/${BINARY}"
chmod +x "${INSTALL_DIR}/${BINARY}"

success "Installed to ${INSTALL_DIR}/${BINARY}"

echo ""
success "${BOLD}squadron ${VERSION} is ready!${NC}"
echo -e "  Run ${BOLD}${INSTALL_DIR}/squadron --help${NC} to get started."
