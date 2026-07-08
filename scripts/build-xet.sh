#!/usr/bin/env bash
# Build hfdownloader with xet-core download support (-tags xet).
#
# Requires:
#   - a Rust toolchain (cargo)
#   - XET_CORE_DIR pointing at a local xet-core checkout that contains the
#     xet_capi crate (branch with the C API, e.g. assaf/c-api)
#
# Usage:
#   XET_CORE_DIR=/path/to/xet-core scripts/build-xet.sh [go build args...]
#
# Produces ./hfdownloader-xet in the repo root by default.
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"

if [[ -z "${XET_CORE_DIR:-}" ]]; then
    echo "error: XET_CORE_DIR must point to a local xet-core checkout" >&2
    exit 1
fi
if [[ ! -d "$XET_CORE_DIR/xet_capi" ]]; then
    echo "error: $XET_CORE_DIR/xet_capi not found (need the xet_capi C API crate)" >&2
    exit 1
fi

echo "==> Building xet_capi static library (cargo)"
( cd "$XET_CORE_DIR" && cargo build -p xet_capi --release )

INCLUDE_DIR="$XET_CORE_DIR/xet_capi/include"
STATIC_LIB="$XET_CORE_DIR/target/release/libxet_capi.a"
if [[ ! -f "$STATIC_LIB" ]]; then
    echo "error: expected static lib at $STATIC_LIB" >&2
    exit 1
fi

# Platform-specific native libraries the Rust staticlib depends on. These come
# from `cargo rustc -p xet_capi --release --crate-type staticlib -- \
#   --print native-static-libs`.
case "$(uname -s)" in
    Darwin)
        NATIVE_LIBS="-framework Security -framework CoreFoundation -framework SystemConfiguration -framework IOKit -lobjc -liconv"
        ;;
    Linux)
        NATIVE_LIBS="-lpthread -ldl -lm"
        ;;
    MINGW*|MSYS*|CYGWIN*)
        NATIVE_LIBS="-lws2_32 -luserenv -lbcrypt -lntdll -lcrypt32 -lsecur32 -lncrypt"
        ;;
    *)
        echo "warning: unknown platform $(uname -s); no native libs added" >&2
        NATIVE_LIBS=""
        ;;
esac

export CGO_ENABLED=1
export CGO_CFLAGS="-I$INCLUDE_DIR"
export CGO_LDFLAGS="$STATIC_LIB $NATIVE_LIBS"

OUT="${OUT:-$REPO_ROOT/hfdownloader-xet}"
echo "==> Building hfdownloader (-tags xet) -> $OUT"
( cd "$REPO_ROOT" && go build -tags xet -o "$OUT" "$@" ./cmd/hfdownloader )

echo "==> Done: $OUT"
