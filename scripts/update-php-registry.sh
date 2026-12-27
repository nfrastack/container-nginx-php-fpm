#! /usr/bin/env nix-shell
#! nix-shell -i bash -p curl jq gnused gnutar gzip

# update-php-registry.sh - refresh PHP release hashes and PECL pins.
# No Python. Follows the nix-modules/pkgs fetch_hash.sh pattern:
# nix-shell shebang, curl + jq + sed, edits YAML in place.
#
# Usage: ./scripts/update-php-registry.sh [--write] [--check]
#   (default with no args is --check; --write applies changes)

set -euo pipefail
cd "$(dirname "$0")/.."

REGISTRY="rootfs/container/data/php/modules.yaml"
BRANCHES="8.6 8.5 8.4 8.3 8.2 8.1 8.0 7.4 7.3"
UA="nfrastack-php-registry-updater"

usage() {
    echo "Usage: $0 [--write] [--check]" >&2
}

MODE="check"
for arg in "${@:-}"; do
    case "${arg}" in
        --write) MODE="write" ;;
        --check) MODE="check" ;;
        -h|--help) usage; exit 0 ;;
        *) echo "unknown arg: ${arg}" >&2; usage; exit 2 ;;
    esac
done

tmpdir="$(mktemp -d)"
trap 'rm -rf "${tmpdir}"' EXIT

php_release() {
    local branch="$1"
    curl -fsSL -A "${UA}" "https://www.php.net/releases/index.php?json&version=${branch}" \
        | jq -r '[.version, .source[0].sha256] | @tsv'
}

pecl_stable_versions() {
    local pkg="$1"
    curl -fsSL -A "${UA}" "https://pecl.php.net/rest/r/${pkg}/allreleases.xml" 2>/dev/null \
        | grep -oP '<r><v>\K[^<]+(?=</v><s>stable</s>)' || true
}

pecl_php_bounds() {
    local pkg="$1" ver="$2"
    local tgz="${tmpdir}/${pkg}-${ver}.tgz"
    if ! curl -fsSL -A "${UA}" "https://pecl.php.net/get/${pkg}-${ver}.tgz" -o "${tgz}" 2>/dev/null; then
        return 1
    fi
    local xml
    xml="$(tar xzOf "${tgz}" package.xml 2>/dev/null || tar xzOf "${tgz}" "${pkg}-${ver}/package.xml" 2>/dev/null || true)"
    [ -n "${xml}" ] || return 1
    local low high
    low="$(printf '%s' "${xml}" | grep -oP '<min>\K[^<]+' | head -1 || true)"
    high="$(printf '%s' "${xml}" | grep -oP '<max>\K[^<]+' | head -1 || true)"
    printf '%s\t%s\n' "${low:-}" "${high:-}"
}

ver_ge() {
    # ver_ge have low -> 0 if have >= low (empty low always passes)
    local have="$1" low="$2"
    [ -z "${low}" ] && return 0
    [ "$(printf '%s\n%s' "${low}" "${have}" | sort -V | head -1)" = "${low}" ]
}

ver_le() {
    local have="$1" high="$2"
    [ -z "${high}" ] && return 0
    [ "$(printf '%s\n%s' "${have}" "${high}" | sort -V | tail -1)" = "${high}" ]
}

choose_for_branch() {
    local pkg="$1" branch="$2"
    local v low high bounds
    while read -r v; do
        [ -n "${v}" ] || continue
        bounds="$(pecl_php_bounds "${pkg}" "${v}" || true)"
        [ -n "${bounds}" ] || continue
        low="$(printf '%s' "${bounds}" | cut -f1)"
        high="$(printf '%s' "${bounds}" | cut -f2)"
        if ver_ge "${branch}.0" "${low}" && ver_le "${branch}.99" "${high}"; then
            printf '%s\n' "${v}"
            return 0
        fi
    done < <(pecl_stable_versions "${pkg}" | sort -Vr)
    return 1
}

declare -A PHP_VER PHP_SHA
for b in ${BRANCHES}; do
    IFS=$'\t' read -r ver sha < <(php_release "${b}")
    PHP_VER["${b}"]="${ver}"
    PHP_SHA["${b}"]="${sha}"
    echo "PHP ${b}: ${ver} (${sha})"
done

cp "${REGISTRY}" "${tmpdir}/modules.yaml.new"

# Refresh php_versions block
{
    printf 'php_versions:\n'
    for b in ${BRANCHES}; do
        printf '  "%s": {version: "%s", sha256: "%s"}\n' "${b}" "${PHP_VER[${b}]}" "${PHP_SHA[${b}]}"
    done
} > "${tmpdir}/php_versions.txt"
# Replace php_versions block with sed + ed-style splice (no python):
# delete existing block lines, insert new ones after 'version: 1'
awk '
    /^php_versions:$/ { inblock=1; next }
    inblock && /^  "/ { next }
    inblock && !/^  "/ { inblock=0 }
    { print }
' "${tmpdir}/modules.yaml.new" > "${tmpdir}/modules.yaml.tmp"
awk -v block="$(cat "${tmpdir}/php_versions.txt")" '
    /^version: 1$/ { print; print block; next }
    { print }
' "${tmpdir}/modules.yaml.tmp" > "${tmpdir}/modules.yaml.new"

# Refresh PECL pins per module (skip bundled + buildable:false)
mapfile -t modules < <(grep -oP '^  \K[A-Za-z0-9_.+-]+(?=:)' "${REGISTRY}")
for mod in "${modules[@]}"; do
    block="$(awk "/^  ${mod}:/,/^  [A-Za-z0-9_.+-]+:/" "${tmpdir}/modules.yaml.new" | head -n -1)"
    [ -n "${block}" ] || block="$(awk "/^  ${mod}:/,0" "${tmpdir}/modules.yaml.new")"
    echo "${block}" | grep -q 'kind: *bundled' && continue
    echo "${block}" | grep -q 'buildable: *false' && continue
    pecl_name="$(printf '%s' "${block}" | grep -oP '^\s*pecl: *\K\S+' | head -1 || true)"
    [ -n "${pecl_name}" ] || pecl_name="${mod}"
    declare -A pins=()
    for b in ${BRANCHES}; do
        if v="$(choose_for_branch "${pecl_name}" "${b}" 2>/dev/null)"; then
            pins["${b}"]="${v}"
        fi
    done
    [ "${#pins[@]}" -gt 0 ] || { echo "WARN ${mod}: no compatible stable release found" >&2; continue; }
    default="${pins[8.6]:-${pins[8.5]:-}}"
    [ -n "${default}" ] || continue
    # Rewrite version: + versions: block for this module via awk splice
    awk -v mod="${mod}" -v def="${default}" -v pinlist="$(for b in ${BRANCHES}; do [ -n "${pins[${b}]:-}" ] && printf '%s=%s;' "${b}" "${pins[${b}]}"; done)" '
        BEGIN { split(pinlist, arr, ";") }
        $0 == "  " mod ":" { inmod=1; print; next }
        inmod && /^  [A-Za-z0-9_.+-]+:/ { inmod=0 }
        inmod && /^    version:/ { printf "    version: \"%s\"\n", def; printf "    versions:\n"; for (i in arr) { if (arr[i]!="") { split(arr[i], kv, "="); printf "      \"%s\": \"%s\"\n", kv[1], kv[2] } } ; skipver=1; next }
        inmod && skipver && /^    versions:/ { next }
        inmod && skipver && /^      "/ { next }
        inmod && skipver && !/^      "/ { skipver=0 }
        { print }
    ' "${tmpdir}/modules.yaml.new" > "${tmpdir}/modules.yaml.tmp" && mv "${tmpdir}/modules.yaml.tmp" "${tmpdir}/modules.yaml.new"
    echo "pinned ${mod} -> ${default}"
done

if cmp -s "${REGISTRY}" "${tmpdir}/modules.yaml.new"; then
    echo "registry is current"
    exit 0
fi
if [ "${MODE}" = "write" ]; then
    cp "${tmpdir}/modules.yaml.new" "${REGISTRY}"
    echo "updated registry"
else
    echo "updates available; rerun with --write"
    exit 1
fi
