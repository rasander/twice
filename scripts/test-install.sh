#!/bin/sh
# Exercise the piped installer offline. With a dist directory, install the real host build.
set -eu

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
export TWICE_INSTALL_DIR="$work/bin dir"
export PATH="$work:$PATH"
export assets=${1:-"$work/assets"}
export requests="$work/requests"
unset USE_PRERELEASE
twice=$TWICE_INSTALL_DIR/twice

cat > "$work/curl" <<'EOF'
#!/bin/sh
set -eu
while [ "$1" != "-o" ]; do shift; done
printf '%s\n' "$3" >> "$requests"
case $3 in
    "https://api.github.com/repos/rasander/twice/releases?per_page=100&page="*)
        cp "$assets/releases-${3##*=}.json" "$2" ;;
    *) cp "$assets/${3##*/}" "$2" ;;
esac
EOF
chmod +x "$work/curl"

if [ "$#" -gt 0 ]; then
    sh < "$assets/install.sh"
    version=$("$twice" --version)
    if [ "$#" -gt 1 ]; then
        [ "$version" = "twice $2" ]
    fi
    base=https://github.com/rasander/twice/releases/download/${version#twice }
    grep -Fqx "$base/checksums.txt" "$requests"
    grep -Fq "$base/twice-" "$requests"
    exit 0
fi

cat > "$work/uname" <<'EOF'
#!/bin/sh
case "$1" in
    -s) echo "$test_os" ;;
    -m) echo "$test_arch" ;;
esac
EOF
chmod +x "$work/uname"
mkdir "$assets"

package() {
    printf '#!/bin/sh\n%s\n' "$1" > "$assets/$asset"
    if command -v sha256sum >/dev/null 2>&1; then
        (cd "$assets" && sha256sum twice-* > checksums.txt)
    else
        (cd "$assets" && shasum -a 256 twice-* > checksums.txt)
    fi
}

install_version() {
    package "echo twice $1"
    sh < install.sh > "$work/log"
    [ "$("$twice" --version)" = "twice $1" ]
}

reject_update() {
    before=$("$twice" --version)
    if sh < install.sh > "$work/log" 2>&1; then
        echo "Unexpected install success" >&2
        exit 1
    fi
    grep -Fq "$1" "$work/log" || { cat "$work/log" >&2; exit 1; }
    [ "$("$twice" --version)" = "$before" ]
}

export test_os=Linux test_arch=x86_64
asset=twice-linux-amd64
install_version v1
install_version v2
grep -Fqx 'https://github.com/rasander/twice/releases/latest/download/twice-linux-amd64' "$requests"
if grep -Fq api.github.com "$requests"; then exit 1; fi
printf 'exit 1\n' > "$assets/$asset"
reject_update 'SHA-256 check failed'
package 'exit 1'
reject_update 'could not run'
package 'echo unrelated'
reject_update 'unexpected version'
test_arch=aarch64
reject_update 'could not download'
test_arch=unsupported
reject_update 'unsupported architecture'
test_os=Linux test_arch=aarch64
asset=twice-linux-arm64
install_version v3
test_os=Darwin test_arch=arm64
asset=twice-darwin-arm64
install_version v4
test_arch=x86_64
asset=twice-darwin-amd64
install_version v5

export USE_PRERELEASE=invalid
reject_update 'set USE_PRERELEASE'
export USE_PRERELEASE=1
if command -v jq >/dev/null 2>&1; then
    : > "$requests"
    cat > "$assets/releases-1.json" <<'EOF'
[
  {"tag_name":"v1.0.0","prerelease":false,"draft":false},
  {"tag_name":"v2.0.0-alpha.1","prerelease":true,"draft":true}
]
EOF
    reject_update 'no published Twice prerelease'
    [ "$(wc -l < "$requests")" -eq 1 ]
    printf '[]\n' > "$assets/releases-1.json"
    reject_update 'no published Twice prerelease'
    printf 'invalid\n' > "$assets/releases-1.json"
    reject_update 'invalid GitHub releases response'

    # A prerelease alone is enough. An update must use the same tag for both files.
    cat > "$assets/releases-1.json" <<'EOF'
[{"tag_name":"v0.1.0-rc.1","prerelease":true,"draft":false,"published_at":"2026-01-01T12:00:00Z"}]
EOF
    install_version v0.1.0-rc.1
    jq '. + [range(99) | {prerelease:false,draft:false}]' "$assets/releases-1.json" > "$work/page"
    mv "$work/page" "$assets/releases-1.json"
    cat > "$assets/releases-2.json" <<'EOF'
[
  {"tag_name":"v0.1.0-rc.3","prerelease":true,"draft":true,"published_at":"2026-01-05T12:00:00Z"},
  {"tag_name":"v0.1.0","prerelease":false,"draft":false,"published_at":"2026-01-04T12:00:00Z"},
  {"tag_name":"v0.1.0-rc.2","prerelease":true,"draft":false,"published_at":"2026-01-03T12:00:00Z"}
]
EOF
    USE_PRERELEASE=true
    reject_update 'does not match prerelease'
    : > "$requests"
    install_version v0.1.0-rc.2
    base=https://github.com/rasander/twice/releases/download/v0.1.0-rc.2
    grep -Fqx "$base/checksums.txt" "$requests"
    grep -Fqx "$base/$asset" "$requests"
else
    reject_update 'install jq'
fi

[ -z "$(find "$TWICE_INSTALL_DIR" -name '.twice.*')" ]
echo "Installer checks passed"
