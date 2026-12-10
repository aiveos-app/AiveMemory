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
export AIVEMEM_CONFIG="$scratch/config & 100%.toml"
export AIVEMEM_BACKUP_DIR="$scratch/backups"
export XDG_CONFIG_HOME="$scratch/config"
export TEST_ASSETS="$scratch/release"
export TEST_STATE="$scratch/state"
export TEST_SERVICE="$scratch/service"
export TEST_OS=Linux TEST_ARCH=x86_64 TEST_TAG=v1.3.0
unset AIVEMEM_VERSION AIVEMEM_NO_AUTOSTART AIVEMEM_DATA_DIR AIVEMEM_LISTEN
mkdir -p "$TEST_SERVICE"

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
cat > "$scratch/bin/loginctl" <<'EOF_LOGINCTL'
#!/bin/sh
set -eu
case "$1" in
    show-user) [ ! -f "$TEST_SERVICE/linger" ] || printf 'yes\n' ;;
    --no-ask-password)
        [ "$2" = enable-linger ]
        touch "$TEST_SERVICE/linger"
        ;;
    *) exit 1 ;;
esac
EOF_LOGINCTL

cat > "$scratch/bin/systemctl" <<'EOF_SYSTEMCTL'
#!/bin/sh
set -eu
[ "$1" = --user ]
case "$2" in
    daemon-reload) ;;
    enable) [ -f "$3" ] ;;
    restart) [ "$3" = aivemem.service ] ;;
    *) exit 1 ;;
esac
printf '%s\n' "$2" >> "$TEST_SERVICE/systemctl"
EOF_SYSTEMCTL

cat > "$scratch/bin/sudo" <<'EOF_SUDO'
#!/bin/sh
set -eu
case "$1 $2" in
    'install -o')
        shift 7
        cp "$1" "$TEST_SERVICE/daemon.plist"
        ;;
    'launchctl print') [ -f "$TEST_SERVICE/launchd" ] ;;
    'launchctl bootout') rm "$TEST_SERVICE/launchd" ;;
    'launchctl enable') ;;
    'launchctl bootstrap') touch "$TEST_SERVICE/launchd" ;;
    *) exit 1 ;;
esac
EOF_SUDO

if ! command -v plutil >/dev/null; then
    printf '#!/bin/sh\n[ "$1" = -lint ] && [ "$2" = -- ] && [ -s "$3" ]\n' > "$scratch/bin/plutil"
fi
chmod +x "$scratch/bin/"*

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
[ "$config" = "${TEST_CONFIG:-$AIVEMEM_CONFIG}" ]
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
AIVEMEM_DATA_DIR='relative data' AIVEMEM_LISTEN=127.0.0.1:24811 sh "$installer"
[ "$("$AIVEMEM_INSTALL_DIR/aivemem" version)" = "aivemem 1.3.0" ]
[ "$(cat "$AIVEMEM_CONFIG")" = "config 1.3.0" ]
[ -f "$TEST_SERVICE/linger" ]
[ "$(cat "$TEST_SERVICE/systemctl")" = "$(printf 'daemon-reload\nenable\nrestart\n')" ]
unit=$XDG_CONFIG_HOME/systemd/user/aivemem.service
grep -Fq '"--config" "'"$scratch"'/config & 100%%.toml"' "$unit"
grep -Fq '"--data-dir" "relative data" "--listen" "127.0.0.1:24811"' "$unit"

printf 'existing data\n' > "$TEST_STATE"
TEST_TAG=v1.4.0 sh "$installer"
[ "$("$AIVEMEM_INSTALL_DIR/aivemem" version)" = "aivemem 1.4.0" ]
[ "$(cat "$AIVEMEM_CONFIG")" = "config 1.3.0" ]
[ "$(grep -c '^restart$' "$TEST_SERVICE/systemctl")" -eq 2 ]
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
[ -f "$TEST_SERVICE/launchd" ]
grep -Fq "<string>$(id -un)</string>" "$TEST_SERVICE/daemon.plist"
grep -Fq '<string>'"$scratch"'/config &amp; 100%.toml</string>' "$TEST_SERVICE/daemon.plist"
grep -Fq '<key>RunAtLoad</key><true/>' "$TEST_SERVICE/daemon.plist"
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
cp "$TEST_SERVICE/systemctl" "$TEST_SERVICE/before-manual"
AIVEMEM_NO_AUTOSTART=1 TEST_TAG=v9.9.9 AIVEMEM_INSTALL_DIR="$scratch/stable/bin" AIVEMEM_CONFIG="$scratch/stable-config.toml" sh "$stable_installer"
[ "$("$scratch/stable/bin/aivemem" version)" = "aivemem 1.4.0" ]
[ "$(cat "$scratch/stable-config.toml")" = "config 1.4.0" ]
cmp "$TEST_SERVICE/before-manual" "$TEST_SERVICE/systemctl"

nas_dir="$scratch/nas share's app"
unavailable_home=$scratch/unavailable-home
mkdir -p "$nas_dir"
touch "$unavailable_home"
(
    cd "$nas_dir"
    unset AIVEMEM_INSTALL_DIR AIVEMEM_CONFIG AIVEMEM_BACKUP_DIR XDG_CONFIG_HOME
    export TEST_CONFIG="$nas_dir/config.toml"
    env HOME="$unavailable_home" AIVEMEM_VERSION=v1.4.0 sh < "$installer" > "$scratch/nas-install.log"
    [ "$(./bin/aivemem version)" = "aivemem 1.4.0" ]
    [ "$(cat config.toml)" = "config 1.4.0" ]
    grep -Fq " serve --config '" "$scratch/nas-install.log"
    grep -Fq "share'\\''s app" "$scratch/nas-install.log"
    env HOME="$unavailable_home" sh < "$preview_installer"
    [ "$(./bin/aivemem version)" = "aivemem 1.5.0-preview.1" ]
    [ "$(cat config.toml)" = "config 1.4.0" ]
    set -- backups/*/memory.db
    [ "$#" -eq 1 ]
    cmp "$1" "$TEST_STATE"
    if env HOME="$unavailable_home" AIVEMEM_INSTALL_DIR="$unavailable_home/bin" \
        AIVEMEM_NO_AUTOSTART=1 AIVEMEM_VERSION=v1.4.0 sh < "$installer"; then
        printf 'Expected an invalid explicit installation directory to fail.\n' >&2
        exit 1
    fi
    [ "$(./bin/aivemem version)" = "aivemem 1.5.0-preview.1" ]
)
cmp "$TEST_SERVICE/before-manual" "$TEST_SERVICE/systemctl"

(
    unset AIVEMEM_INSTALL_DIR AIVEMEM_CONFIG AIVEMEM_BACKUP_DIR XDG_CONFIG_HOME
    writable_home="$scratch/ordinary home"
    export TEST_CONFIG="$writable_home/.config/aivemem/config.toml"
    mkdir -p "$(dirname "$TEST_CONFIG")"
    env HOME="$writable_home" AIVEMEM_VERSION=v1.4.0 sh < "$installer"
    [ "$("$writable_home/.local/bin/aivemem" version)" = "aivemem 1.4.0" ]
    [ "$(cat "$TEST_CONFIG")" = "config 1.4.0" ]
    [ -f "$writable_home/.config/systemd/user/aivemem.service" ]
)
printf 'POSIX installer smoke passed.\n'
