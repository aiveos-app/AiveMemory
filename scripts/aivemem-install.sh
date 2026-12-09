#!/bin/sh
# Installs a verified AiveMemory release for the current user.
set -eu
umask 077

fail() {
    printf 'aivemem installer: %s\n' "$*" >&2
    exit 1
}

case "$(uname -s)" in
    Linux) platform=linux ;;
    Darwin) platform=darwin ;;
    *) fail 'Use this installer on Linux or macOS.' ;;
esac

case "$(uname -m)" in
    x86_64|amd64)
        architecture=amd64
        if [ "$platform" = darwin ] && [ "$(sysctl -in sysctl.proc_translated 2>/dev/null || :)" = 1 ]; then
            architecture=arm64
        fi ;;
    aarch64|arm64) architecture=arm64 ;;
    *) fail 'Supported architectures are AMD64 and ARM64.' ;;
esac

for tool in curl tar awk; do
    command -v "$tool" >/dev/null 2>&1 || fail "Install $tool and try again."
done

if command -v sha256sum >/dev/null 2>&1; then
    sha256() { sha256sum < "$1"; }
elif command -v shasum >/dev/null 2>&1; then
    sha256() { shasum -a 256 < "$1"; }
else
    fail 'Install sha256sum or shasum and try again.'
fi

download() {
    curl -q -fsSL --proto '=https' --proto-redir '=https' --connect-timeout 10 --max-time 180 --retry 2 "$@"
}

release_base=${AIVEMEM_RELEASE_BASE:-https://github.com/aidreamwin/AiveMemory}
release_base=${release_base%/}
case "$release_base" in
    https://*) ;;
    *) fail 'AIVEMEM_RELEASE_BASE must be an HTTPS release repository URL.' ;;
esac

# The release workflow fills these in for published installers. Programs
# served from releases/latest/download or releases/download/latest therefore
# install the matching release without resolving a version at run time.
default_tag=''
default_version=''
if [ -n "${AIVEMEM_VERSION:-}" ]; then
    version=${AIVEMEM_VERSION#v}
    tag=v$version
else
    tag=$default_tag
    version=$default_version
    if [ -z "$tag" ]; then
        release_url=$(download -o /dev/null -w '%{url_effective}' "$release_base/releases/latest") ||
            fail 'Could not find the latest stable release.'
        case "$release_url" in
            "$release_base"/releases/tag/v*) tag=${release_url##*/} ;;
            *) fail 'The latest release did not resolve to an AiveMemory version tag.' ;;
        esac
    fi
    if [ -z "$version" ]; then
        version=${tag#v}
    fi
fi
case "$version" in
    ''|*[!A-Za-z0-9.-]*) fail 'Use a version such as v1.3.0.' ;;
esac
printf '%s\n' "$version" | awk '/^[0-9]+\.[0-9]+\.[0-9]+(-[A-Za-z0-9.-]+)?$/ { valid=1 } END { exit !valid }' ||
    fail 'Use a version such as v1.3.0.'

install_dir=${AIVEMEM_INSTALL_DIR:-${HOME:?Set HOME or AIVEMEM_INSTALL_DIR.}/.local/bin}
case "$install_dir" in
    /*) ;;
    *) fail 'AIVEMEM_INSTALL_DIR must be an absolute directory path.' ;;
esac
mkdir -p "$install_dir" || fail "Could not create $install_dir."
target=$install_dir/aivemem
[ ! -d "$target" ] || fail "$target is a directory."
staging=$(mktemp -d "$install_dir/.aivemem-install.XXXXXXXXXX") ||
    fail "Could not stage the release in $install_dir."
case "$staging" in
    "$install_dir"/.aivemem-install.*) ;;
    *) fail "Unexpected staging directory for $install_dir." ;;
esac
trap 'rm -rf "$staging"' 0
trap 'exit 1' HUP INT TERM

package=aivemem-$version-$platform-$architecture
archive=$package.tar.gz
asset_url=$release_base/releases/download/$tag/$archive
printf 'Downloading AiveMemory %s for %s/%s...\n' "$version" "$platform" "$architecture"
download "$asset_url" -o "$staging/$archive" || fail "Could not download $archive."
download "$asset_url.sha256" -o "$staging/$archive.sha256" || fail 'Could not download the release checksum.'

expected=$(awk -v asset="$archive" '
    {
        sub(/\r$/, "")
        name = $2
        sub(/^\*/, "", name)
        if (NF == 2 && name == asset && length($1) == 64 && $1 !~ /[^[:xdigit:]]/) {
            hash = tolower($1)
            matches++
        }
    }
    END {
        if (matches != 1) exit 1
        print hash
    }
' "$staging/$archive.sha256") || fail 'The release checksum file is invalid.'
actual=$(sha256 "$staging/$archive") || fail 'Could not compute the archive checksum.'
[ "${actual%% *}" = "$expected" ] || fail 'The release archive failed SHA-256 verification.'

# Stream only the expected binary so the archive cannot write outside staging.
staged_binary=$staging/aivemem
tar -xOzf "$staging/$archive" "$package/aivemem" > "$staged_binary" ||
    fail 'Could not extract the AiveMemory executable.'
chmod 755 "$staged_binary"
[ "$("$staged_binary" version)" = "aivemem $version" ] || fail 'The executable version did not match the release tag.'

if [ -n "${AIVEMEM_CONFIG:-}" ]; then
    set -- --config "$AIVEMEM_CONFIG"
else
    set --
fi

if [ -e "$target" ] || [ -L "$target" ]; then
    installed_version=$("$target" version 2>/dev/null) || installed_version=
    if [ "$installed_version" != "aivemem $version" ]; then
        backup_root=${AIVEMEM_BACKUP_DIR:-${HOME:?Set HOME or AIVEMEM_BACKUP_DIR.}/.local/share/aivemem/backups}
        case "$backup_root" in
            /*) ;;
            *) fail 'AIVEMEM_BACKUP_DIR must be an absolute directory path.' ;;
        esac
        mkdir -p "$backup_root" || fail "Could not create $backup_root."
        stamp=$(date -u '+%Y%m%dT%H%M%SZ')
        backup_dir=$(mktemp -d "$backup_root/$stamp.XXXXXXXXXX") ||
            fail "Could not prepare a database backup in $backup_root."
        backup_file=$backup_dir/memory.db
        if ! "$staged_binary" backup "$@" --if-exists --output "$backup_file" --yes; then
            rmdir "$backup_dir" 2>/dev/null || :
            fail 'The database backup failed. Check the error and run the installer again.'
        fi
        if [ -f "$backup_file" ]; then
            printf 'Database backup saved to %s\n' "$backup_file"
        else
            rmdir "$backup_dir"
        fi
    fi
fi

"$staged_binary" init "$@" --if-needed || fail 'Could not initialize AiveMemory.'

# The staged executable and its target share a filesystem for atomic replacement.
[ ! -d "$target" ] || fail "$target is a directory."
mv -f "$staged_binary" "$target" || fail "Could not install $target."
printf 'AiveMemory %s is installed at %s\n' "$version" "$target"
if [ "$(command -v aivemem || :)" = "$target" ]; then
    printf 'Start AiveMemory with aivemem serve.\n'
else
    printf 'Start AiveMemory with "%s" serve. Put "%s" first in PATH for the aivemem command.\n' "$target" "$install_dir"
fi
printf 'Restart a running service that uses this executable to load the installed version.\n'
