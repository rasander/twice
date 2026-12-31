#!/bin/sh
set -eu

fail() {
    printf 'twice: %s\n' "$*" >&2
    exit 1
}

download() {
    curl -qfsSL --proto '=https' --retry 3 --connect-timeout 10 -o "$tmp/$1" "$2" ||
        fail "could not download $2"
}

select_prerelease() {
    command -v jq >/dev/null 2>&1 || fail "install jq to use USE_PRERELEASE=1"

    # GitHub's latest endpoint excludes prereleases. Compare publication
    # times across pages because a draft can be published long after tagging.
    page=1
    while :; do
        file=releases-$page.json
        download "$file" "https://api.github.com/repos/rasander/twice/releases?per_page=100&page=$page"
        count=$(jq -e 'arrays | length' "$tmp/$file") || fail "invalid GitHub releases response"
        [ "$count" = 100 ] || break
        page=$((page + 1))
    done
    tag=$(jq -sr '
        [.[][] | select(.prerelease == true and .draft == false)]
        | max_by([.published_at, .id]) | .tag_name // empty
    ' "$tmp"/releases-*.json) || fail "could not read GitHub prereleases"
    case $tag in
        "") fail "no published Twice prerelease found" ;;
        .|..|*[!a-zA-Z0-9._-]*) fail "unsupported prerelease tag" ;;
    esac
    release=https://github.com/rasander/twice/releases/download/$tag
    printf 'Selected Twice prerelease %s\n' "$tag"
}

install_twice() {
    # Release copies pin this URL so both downloads come from the same tag.
    release=https://github.com/rasander/twice/releases/latest/download
    case $(uname -s) in
        Linux) os=linux ;;
        Darwin) os=darwin ;;
        *) fail "unsupported operating system: $(uname -s)" ;;
    esac
    case $(uname -m) in
        x86_64|amd64) arch=amd64 ;;
        arm64|aarch64) arch=arm64 ;;
        *) fail "unsupported architecture: $(uname -m)" ;;
    esac
    asset=twice-$os-$arch

    dir=${TWICE_INSTALL_DIR:-}
    if [ -z "$dir" ]; then
        if [ "$(id -u)" = 0 ]; then
            dir=/usr/local/bin
        else
            dir=${HOME:?}/.local/bin
        fi
    fi
    case $dir in
        /*) ;;
        *) fail "TWICE_INSTALL_DIR must be an absolute path" ;;
    esac
    dest=$dir/twice
    if [ -L "$dest" ] || [ -d "$dest" ]; then
        fail "refusing to replace a symlink or directory at $dest"
    fi
    mkdir -p "$dir"
    tmp=$(mktemp -d "$dir/.twice.XXXXXX")
    trap 'rm -rf "$tmp"' EXIT
    trap 'exit 1' HUP INT TERM

    tag=
    case ${USE_PRERELEASE:-0} in
        1|true|yes) select_prerelease ;;
        0|false|no) ;;
        *) fail "set USE_PRERELEASE to 1 or 0" ;;
    esac

    printf 'Downloading %s…\n' "$asset"
    download checksums.txt "$release/checksums.txt"
    download "$asset" "$release/$asset"
    expected=$(awk -v file="$asset" '$2 == file { print $1 }' "$tmp/checksums.txt")
    if command -v sha256sum >/dev/null 2>&1; then
        sum=$(sha256sum < "$tmp/$asset")
    elif command -v shasum >/dev/null 2>&1; then
        sum=$(shasum -a 256 < "$tmp/$asset")
    else
        fail "install sha256sum or shasum to verify the download"
    fi
    if [ -z "$expected" ] || [ "${sum%% *}" != "$expected" ]; then
        fail "SHA-256 check failed for $asset"
    fi

    # Check that the binary runs before replacing the old one on the same filesystem.
    chmod 755 "$tmp/$asset"
    version=$("$tmp/$asset" --version) || fail "the downloaded binary could not run"
    case $version in
        "twice "?*) ;;
        *) fail "unexpected version output from $asset" ;;
    esac
    if [ -n "$tag" ] && [ "$version" != "twice $tag" ]; then
        fail "downloaded version does not match prerelease $tag"
    fi
    mv -f "$tmp/$asset" "$dest"
    printf 'Installed %s at %s\n' "$version" "$dest"
    if [ "$(command -v twice || true)" != "$dest" ]; then
        printf 'To use this copy, add %s to the front of your PATH.\n' "$dir"
    fi
}

# Keep the call last so a truncated pipe cannot run a partial installation.
install_twice
