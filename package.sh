#!/usr/bin/env bash
# 交叉编译并打包各平台发布压缩包到 packages/ 目录
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "$0")" && pwd)"
cd "${ROOT_DIR}"

VERSION="$(sed -n 's/^var version string = "\([^"]*\)".*/\1/p' ./tunnel/version.go)"
if [[ -z "${VERSION}" ]]; then
    echo "Failed to parse version from ./tunnel/version.go" >&2
    exit 1
fi

LDFLAGS="-s -w"
OUT_DIR="${ROOT_DIR}/packages"
WORK_DIR="$(mktemp -d)"
trap 'rm -rf "${WORK_DIR}"' EXIT

TARGETS=(
    "linux/386"
    "linux/amd64"
    "linux/arm"
    "linux/arm64"
    "linux/mips"
    "linux/mipsle"
    "linux/mips64"
    "linux/mips64le"
    "windows/386"
    "windows/amd64"
)

rm -rf "${OUT_DIR}"
mkdir -p "${OUT_DIR}"

echo "Building release packages for v${VERSION}"

build_target() {
    local os="$1"
    local arch="$2"
    local pkg_name="s5t_${VERSION}_${os}_${arch}"
    local stage_dir="${WORK_DIR}/${pkg_name}"
    local ext=""
    local -a build_env=("CGO_ENABLED=0" "GOOS=${os}" "GOARCH=${arch}")

    if [[ "${os}" == "windows" ]]; then
        ext=".exe"
    fi

    if [[ "${arch}" == "mips" || "${arch}" == "mipsle" ]]; then
        build_env+=("GOMIPS=softfloat")
    fi

    echo "-> ${os}/${arch}"
    mkdir -p "${stage_dir}"

    env "${build_env[@]}" go build -ldflags "${LDFLAGS}" -o "${stage_dir}/s5ts${ext}" ./cmd/s5ts
    env "${build_env[@]}" go build -ldflags "${LDFLAGS}" -o "${stage_dir}/s5tc${ext}" ./cmd/s5tc

    if [[ "${os}" == "windows" ]]; then
        env "${build_env[@]}" go build -ldflags "${LDFLAGS} -H=windowsgui" -o "${stage_dir}/s5tc-gui.exe" ./cmd/s5tc-gui
    fi

    cp ./LICENSE ./README.md ./README.zh.md ./conf/*.ini "${stage_dir}/"

    if [[ "${os}" == "linux" ]]; then
        mkdir -p "${stage_dir}/gateway" "${stage_dir}/docs"
        cp ./gateway/linux/* "${stage_dir}/gateway/"
        chmod 755 "${stage_dir}/gateway/"*.sh
        cp ./docs/gateway.md ./docs/gateway.zh.md "${stage_dir}/docs/"
    fi

    if [[ "${os}" == "windows" ]]; then
        (cd "${WORK_DIR}" && zip -rq "${OUT_DIR}/${pkg_name}.zip" "${pkg_name}")
    else
        tar -C "${WORK_DIR}" -zcf "${OUT_DIR}/${pkg_name}.tar.gz" "${pkg_name}"
    fi

    rm -rf "${stage_dir}"
}

OPENWRT_TARGETS=(
    "x86_64:amd64"
    "aarch64_generic:arm64"
    "mipsel_24kc:mipsle"
)

build_openwrt_ipk() {
    local openwrt_arch="$1"
    local go_arch="$2"
    local stage_bin_dir="${WORK_DIR}/openwrt_${openwrt_arch}"
    local bin_path="${stage_bin_dir}/s5tc"
    local -a build_env=("CGO_ENABLED=0" "GOOS=linux" "GOARCH=${go_arch}")

    if [[ "${go_arch}" == "mips" || "${go_arch}" == "mipsle" ]]; then
        build_env+=("GOMIPS=softfloat")
    fi

    echo "-> openwrt/${openwrt_arch} (${go_arch})"
    mkdir -p "${stage_bin_dir}"
    env "${build_env[@]}" go build -ldflags "${LDFLAGS}" -o "${bin_path}" ./cmd/s5tc
    sh ./gateway/openwrt/luci-lua/pack-ipk.sh \
        --version "${VERSION}" \
        --arch "${openwrt_arch}" \
        --bin "${bin_path}" \
        --out-dir "${OUT_DIR}"
    rm -rf "${stage_bin_dir}"
}

for target in "${TARGETS[@]}"; do
    build_target "${target%/*}" "${target#*/}"
done

for openwrt_target in "${OPENWRT_TARGETS[@]}"; do
    build_openwrt_ipk "${openwrt_target%%:*}" "${openwrt_target#*:}"
done

if command -v sha256sum >/dev/null 2>&1; then
    (cd "${OUT_DIR}" && sha256sum *.tar.gz *.zip *.ipk > checksums.txt)
elif command -v shasum >/dev/null 2>&1; then
    (cd "${OUT_DIR}" && shasum -a 256 *.tar.gz *.zip *.ipk > checksums.txt)
fi

echo "Packages written to ${OUT_DIR}"
