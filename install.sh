#!/bin/bash
set -euo pipefail

BINARY_NAME="nvihelper"
INSTALL_DIR="/usr/local/bin"
GO_CMD="${GO_CMD:-go}"

cd "$(dirname "$0")"

echo "Building ${BINARY_NAME}..."
${GO_CMD} build -ldflags="-s -w" -o "${BINARY_NAME}" .

echo "Installing to ${INSTALL_DIR}/${BINARY_NAME}..."
sudo install -m 0755 "${BINARY_NAME}" "${INSTALL_DIR}/${BINARY_NAME}"

echo "Cleaning up..."
rm -f "${BINARY_NAME}"

echo "Done. Run '${BINARY_NAME}' to start."
