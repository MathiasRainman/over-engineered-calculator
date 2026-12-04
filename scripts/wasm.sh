#!/bin/sh
# Builds magnitude as WebAssembly (ADR 0008) and copies it to where the game
# service embeds it: internal/game/magwasm/magnitude.wasm. The copy is not
# tracked; scripts/generate.sh (through go generate) and scripts/check.sh run this script, and the
# image build does the same in its Rust stage.
set -eu

cd "$(dirname "$0")/.."
root=$(pwd)

# Only rustup reads magnitude/rust-toolchain.toml, which pins the version and
# lists the wasm target. Put its proxies first, so a distribution's own cargo
# earlier on PATH cannot bypass the pin or lack the target's std.
rustup_bin="${CARGO_HOME:-$HOME/.cargo}/bin"
if [ -x "$rustup_bin/rustup" ]; then
	PATH="$rustup_bin:$PATH"
	export PATH
fi
if ! command -v cargo >/dev/null 2>&1; then
	echo "wasm: cargo not found; install Rust via rustup (https://rustup.rs)" >&2
	exit 1
fi

cd magnitude
cargo build --locked --quiet --profile wasm --target wasm32-unknown-unknown -p magnitude-wasm
built=target/wasm32-unknown-unknown/wasm/magnitude_wasm.wasm
embedded="$root/internal/game/magwasm/magnitude.wasm"
# Copy only on change, so go's build cache keeps the game packages.
if ! cmp -s "$built" "$embedded"; then
	cp "$built" "$embedded"
	chmod 0644 "$embedded"
fi
