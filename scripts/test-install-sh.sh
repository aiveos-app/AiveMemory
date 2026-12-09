#!/bin/sh
# Run the installer against local release fixtures in an isolated directory.
set -eu

installer=$(cd "$(dirname "$0")" && pwd)/aivemem-install.sh
scratch_root=$(cd "${TMPDIR:-/tmp}" && pwd -P)
scratch=$(mktemp -d "$scratch_root/aivemem-installer-test.XXXXXXXXXX")
case "$scratch" in "$scratch_root"/aivemem-installer-test.*) ;; *) exit 1 ;; esac
trap 'rm -rf "$scratch"' 0

mkdir -p "$scratch/bin" "$scratch/release"
export PATH="$scratch/bin:$PATH"
export AIVEMEM_RELEASE_BASE=https://fixture.invalid/aivememory
export AIVEMEM_INSTALL_DIR="$scratch/user bin"
export AIVEMEM_CONFIG="$scratch/config file.toml"
export AIVEMEM_BACKUP_DIR="$scratch/backups"
export TEST_ASSETS="$scratch/release"
export TEST_STATE="$scratch/state"
export TEST_OS=Linux TEST_ARCH=x86_64 TEST_TAG=v1.3.0
unset AIVEMEM_VERSION

cat > "$scratch/bin/uname" <<'EOF_UNAME'
#!/bin/sh
case "$1" in
    -s) printf '%s\n' "$TEST_OS" ;;
    -m) printf '%s\n' "$TEST_ARCH" ;;
esac
EOF_UNAME

cat > "$scratch/bin/sysctl" <<'EOF_SYSCTL'
#!/bin/sh
[ "$1" = -in ] && [ "$2" = sysctl.proc_translated ] || exit 1
[ -n "${TEST_ROSETTA:-}" ] || exit 1
printf '%s\n' "$TEST_ROSETTA"
EOF_SYSCTL

cat > "$scratch/bin/curl" <<'EOF_CURL'
#!/bin/sh
set -eu
while [ "$#" -gt 0 ]; do
    case "$1" in
        -o) output=$2; shift 2 ;;
        https://*) url=$1; shift ;;
        *) shift ;;
    esac
done
case "$url" in
    */releases/latest)
        printf '%s/releases/tag/%s' "$AIVEMEM_RELEASE_BASE" "$TEST_TAG" ;;
    "$AIVEMEM_RELEASE_BASE"/releases/download/*)
        parent=${url%/*}
        cp "$TEST_ASSETS/${parent##*/}/${url##*/}" "$output" ;;
    *) exit 22 ;;
esac
EOF_CURL
chmod +x "$scratch/bin/uname" "$scratch/bin/sysctl" "$scratch/bin/curl"

make_asset() {
    tag=$1
    package="aivemem-${tag#v}-$2-$3"
    mkdir -p "$scratch/$package" "$TEST_ASSETS/$tag"
    printf '#!/bin/sh\napp_version=%s\n' "${tag#v}" > "$scratch/$package/aivemem"
    cat >> "$scratch/$package/aivemem" <<'EOF_AIVEMEM'
set -eu
operation=$1
shift
if [ "$operation" = version ]; then
    printf 'aivemem %s\n' "$app_version"
    exit 0
fi
while [ "$#" -gt 0 ]; do
    case "$1" in
        --config) config=$2; shift 2 ;;
        --output) output=$2; shift 2 ;;
        --if-needed|--if-exists|--yes) shift ;;
        *) exit 2 ;;
    esac
done
[ "$config" = "$AIVEMEM_CONFIG" ]
case "$operation" in
    init)
        [ -e "$config" ] || printf 'config %s\n' "$app_version" > "$config" ;;
    backup)
        [ "${TEST_BACKUP_ERROR:-}" != yes ] || exit 1
        [ ! -e "$TEST_STATE" ] || cp "$TEST_STATE" "$output" ;;
    *) exit 2 ;;
esac
EOF_AIVEMEM
    tar -czf "$TEST_ASSETS/$tag/$package.tar.gz" -C "$scratch" "$package"
    (
        cd "$TEST_ASSETS/$tag"
        if command -v sha256sum >/dev/null 2>&1; then
            sha256sum "$package.tar.gz"
        else
            shasum -a 256 "$package.tar.gz"
        fi
    ) > "$TEST_ASSETS/$tag/$package.tar.gz.sha256"
}

make_asset v1.3.0 linux amd64
make_asset v1.4.0 linux amd64
make_asset v1.5.0 linux amd64
make_asset v1.5.0-preview.1 linux amd64
make_asset v1.4.0 darwin arm64
make_asset v1.5.0 darwin amd64
sh -n "$installer"
sh "$installer"
[ "$("$AIVEMEM_INSTALL_DIR/aivemem" version)" = "aivemem 1.3.0" ]
[ "$(cat "$AIVEMEM_CONFIG")" = "config 1.3.0" ]

printf 'existing data\n' > "$TEST_STATE"
TEST_TAG=v1.4.0 sh "$installer"
[ "$("$AIVEMEM_INSTALL_DIR/aivemem" version)" = "aivemem 1.4.0" ]
[ "$(cat "$AIVEMEM_CONFIG")" = "config 1.3.0" ]
set -- "$AIVEMEM_BACKUP_DIR"/*/memory.db
[ "$#" -eq 1 ]
cmp "$1" "$TEST_STATE"

AIVEMEM_VERSION=1.4.0 sh "$installer"
set -- "$AIVEMEM_BACKUP_DIR"/*/memory.db
[ "$#" -eq 1 ]
if TEST_TAG=v1.5.0 TEST_BACKUP_ERROR=yes sh "$installer"; then
    printf 'Expected the installer to stop after a backup error.\n' >&2
    exit 1
fi
[ "$("$AIVEMEM_INSTALL_DIR/aivemem" version)" = "aivemem 1.4.0" ]

printf 'corrupt\n' >> "$TEST_ASSETS/v1.5.0/aivemem-1.5.0-linux-amd64.tar.gz"
if TEST_TAG=v1.5.0 sh "$installer"; then
    printf 'Expected the installer to reject a corrupt archive.\n' >&2
    exit 1
fi
[ "$("$AIVEMEM_INSTALL_DIR/aivemem" version)" = "aivemem 1.4.0" ]

TEST_OS=Darwin TEST_ARCH=arm64 AIVEMEM_INSTALL_DIR="$scratch/mac/bin" AIVEMEM_VERSION=v1.4.0 sh "$installer"
[ "$("$scratch/mac/bin/aivemem" version)" = "aivemem 1.4.0" ]
TEST_OS=Darwin TEST_ARCH=x86_64 TEST_ROSETTA=1 AIVEMEM_INSTALL_DIR="$scratch/rosetta/bin" AIVEMEM_VERSION=v1.4.0 sh "$installer"
[ "$("$scratch/rosetta/bin/aivemem" version)" = "aivemem 1.4.0" ]
TEST_OS=Darwin TEST_ARCH=x86_64 AIVEMEM_INSTALL_DIR="$scratch/intel/bin" AIVEMEM_VERSION=v1.5.0 sh "$installer"
[ "$("$scratch/intel/bin/aivemem" version)" = "aivemem 1.5.0" ]

preview_installer=$scratch/aivemem-install-preview.sh
mkdir -p "$TEST_ASSETS/latest"
cp "$TEST_ASSETS"/v1.5.0-preview.1/* "$TEST_ASSETS/latest/"
sed -e "s/^default_tag=''$/default_tag='latest'/" \
    -e "s/^default_version=''$/default_version='1.5.0-preview.1'/" "$installer" > "$preview_installer"
TEST_TAG=v9.9.9 sh "$preview_installer"
[ "$("$AIVEMEM_INSTALL_DIR/aivemem" version)" = "aivemem 1.5.0-preview.1" ]
[ "$(cat "$AIVEMEM_CONFIG")" = "config 1.3.0" ]
set -- "$AIVEMEM_BACKUP_DIR"/*/memory.db
[ "$#" -eq 2 ]
for backup in "$@"; do
    cmp "$backup" "$TEST_STATE"
done
TEST_TAG=v9.9.9 AIVEMEM_VERSION=v1.4.0 sh "$preview_installer"
[ "$("$AIVEMEM_INSTALL_DIR/aivemem" version)" = "aivemem 1.4.0" ]

stable_installer=$scratch/aivemem-install-stable.sh
sed "s/^default_tag=''$/default_tag='v1.4.0'/" "$installer" > "$stable_installer"
TEST_TAG=v9.9.9 AIVEMEM_INSTALL_DIR="$scratch/stable/bin" AIVEMEM_CONFIG="$scratch/stable-config.toml" sh "$stable_installer"
[ "$("$scratch/stable/bin/aivemem" version)" = "aivemem 1.4.0" ]
[ "$(cat "$scratch/stable-config.toml")" = "config 1.4.0" ]
printf 'POSIX installer smoke passed.\n'
