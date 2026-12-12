#!/bin/sh
set -eu

SCRIPT_DIR="$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)"
REPO_ROOT="$(CDPATH= cd -- "$SCRIPT_DIR/../../.." && pwd)"
PACKAGE_NAME="luci-app-s5tunnel"
VERSION=""
ARCH="all"
PKG_ARCH="all"
BIN_FILE="$SCRIPT_DIR/bin/s5tc"
OUT_DIR="$SCRIPT_DIR"

usage() {
	cat <<'EOF'
Usage: pack-ipk.sh [options]
  --version <ver>     Package version (default: read from tunnel/version.go)
  --arch <arch>       Output filename architecture label (default: all)
  --pkg-arch <arch>   opkg control Architecture field (default: all)
  --bin <path>        Path to s5tc binary (default: ./bin/s5tc)
  --out-dir <dir>     Output directory for .ipk (default: script directory)
  -h, --help          Show this help message
EOF
}

while [ "$#" -gt 0 ]; do
	case "$1" in
		--version)
			[ "$#" -ge 2 ] || { echo "Error: --version requires an argument" >&2; exit 1; }
			VERSION="$2"
			shift 2
			;;
		--arch)
			[ "$#" -ge 2 ] || { echo "Error: --arch requires an argument" >&2; exit 1; }
			ARCH="$2"
			shift 2
			;;
		--pkg-arch)
			[ "$#" -ge 2 ] || { echo "Error: --pkg-arch requires an argument" >&2; exit 1; }
			PKG_ARCH="$2"
			shift 2
			;;
		--bin)
			[ "$#" -ge 2 ] || { echo "Error: --bin requires an argument" >&2; exit 1; }
			BIN_FILE="$2"
			shift 2
			;;
		--out-dir)
			[ "$#" -ge 2 ] || { echo "Error: --out-dir requires an argument" >&2; exit 1; }
			OUT_DIR="$2"
			shift 2
			;;
		-h|--help)
			usage
			exit 0
			;;
		*)
			echo "Error: unknown option: $1" >&2
			usage >&2
			exit 1
			;;
	esac
done

if [ -z "$VERSION" ] && [ -f "$REPO_ROOT/tunnel/version.go" ]; then
	VERSION="$(sed -n 's/^var version string = "\([^"]*\)".*/\1/p' "$REPO_ROOT/tunnel/version.go")"
fi
[ -n "$VERSION" ] || VERSION="1.0.0"

mkdir -p "$OUT_DIR"
OUTPUT_IPK="$OUT_DIR/${PACKAGE_NAME}_${VERSION}_${ARCH}.ipk"

PO_FILE="$SCRIPT_DIR/po/zh-cn/s5tunnel.po"
PO2LMO_SCRIPT="$SCRIPT_DIR/scripts/po2lmo.py"

if [ ! -f "$BIN_FILE" ] || [ ! -s "$BIN_FILE" ]; then
	echo "Error: executable binary not found or empty: $BIN_FILE" >&2
	exit 1
fi

if command -v python3 >/dev/null 2>&1; then
	PYTHON_BIN="python3"
elif command -v python >/dev/null 2>&1; then
	PYTHON_BIN="python"
else
	echo "Error: python3 is required to build .lmo translation files" >&2
	exit 1
fi

WORK_DIR="$(mktemp -d "${TMPDIR:-/tmp}/s5tunnel-ipk.XXXXXX")"
trap 'rm -rf "$WORK_DIR"' EXIT INT TERM

DATA_DIR="$WORK_DIR/data"
CONTROL_DIR="$WORK_DIR/control"
mkdir -p "$DATA_DIR/usr/bin" "$DATA_DIR/usr/lib/lua/luci/i18n" "$CONTROL_DIR"

cp -R "$SCRIPT_DIR/files/"* "$DATA_DIR/"
cp "$BIN_FILE" "$DATA_DIR/usr/bin/s5tc"
"$PYTHON_BIN" "$PO2LMO_SCRIPT" "$PO_FILE" "$DATA_DIR/usr/lib/lua/luci/i18n/s5tunnel.zh-cn.lmo"

chmod 755 "$DATA_DIR/usr/bin/s5tc" "$DATA_DIR/etc/init.d/s5tunnel"
chmod 644 "$DATA_DIR/etc/config/s5tunnel" \
	"$DATA_DIR/usr/lib/lua/luci/controller/s5tunnel.lua" \
	"$DATA_DIR/usr/lib/lua/luci/model/cbi/s5tunnel.lua" \
	"$DATA_DIR/usr/lib/lua/luci/view/s5tunnel/status.htm" \
	"$DATA_DIR/usr/lib/lua/luci/i18n/s5tunnel.zh-cn.lmo"

INSTALLED_SIZE="$(du -sk "$DATA_DIR" | awk '{print $1 * 1024}')"

cat > "$CONTROL_DIR/control" <<EOF
Package: $PACKAGE_NAME
Version: $VERSION
Depends: luci-base, ipset, resolveip
Section: luci
Architecture: $PKG_ARCH
License: MIT
Installed-Size: $INSTALLED_SIZE
Description: LuCI support for S5Tunnel TCP transparent proxy gateway
EOF

cat > "$CONTROL_DIR/conffiles" <<'EOF'
/etc/config/s5tunnel
EOF

cat > "$CONTROL_DIR/postinst" <<'EOF'
#!/bin/sh
[ -n "${IPKG_INSTROOT:-}" ] || {
	while uci -q delete ucitrack.@s5tunnel[0] >/dev/null 2>&1; do :; done
	uci -q batch <<-EOT >/dev/null 2>&1 || true
		add ucitrack s5tunnel
		set ucitrack.@s5tunnel[-1].init=s5tunnel
		commit ucitrack
	EOT
	/etc/init.d/s5tunnel enable >/dev/null 2>&1 || true
	rm -f /tmp/luci-indexcache*
	rm -rf /tmp/luci-modulecache/*
}
exit 0
EOF

cat > "$CONTROL_DIR/prerm" <<'EOF'
#!/bin/sh
[ -n "${IPKG_INSTROOT:-}" ] || {
	/etc/init.d/s5tunnel stop >/dev/null 2>&1 || true
	/etc/init.d/s5tunnel disable >/dev/null 2>&1 || true
	uci -q delete firewall.s5tunnel >/dev/null 2>&1 || true
	uci -q commit firewall >/dev/null 2>&1 || true
	while uci -q delete ucitrack.@s5tunnel[0] >/dev/null 2>&1; do :; done
	uci -q commit ucitrack >/dev/null 2>&1 || true
}
exit 0
EOF

chmod 755 "$CONTROL_DIR/postinst" "$CONTROL_DIR/prerm"
chmod 644 "$CONTROL_DIR/control" "$CONTROL_DIR/conffiles"

printf '2.0\n' > "$WORK_DIR/debian-binary"
tar --numeric-owner --owner=0 --group=0 -C "$CONTROL_DIR" -czf "$WORK_DIR/control.tar.gz" .
tar --numeric-owner --owner=0 --group=0 -C "$DATA_DIR" -czf "$WORK_DIR/data.tar.gz" .
tar --numeric-owner --owner=0 --group=0 -C "$WORK_DIR" -czf "$OUTPUT_IPK" ./debian-binary ./control.tar.gz ./data.tar.gz

echo "Package built: $OUTPUT_IPK"
