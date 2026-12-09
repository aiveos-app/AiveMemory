# Release packages

Each release has an AMD64 and ARM64 archive for Windows, macOS and Linux. Windows archives use ZIP. macOS and Linux archives use tar.gz. Packages include the executable, configuration example, documentation, MIT license and dependency notices.

Verify the downloaded archive before extracting it.

```sh
sha256sum -c aivemem-1.3.0-linux-amd64.tar.gz.sha256
```

On macOS use `shasum -a 256 -c`. On Windows use `Get-FileHash -Algorithm SHA256` and compare the hash to the matching `.sha256` file.

The GitHub workflow builds and tests all six native targets, checks that a release tag matches the executable version, and releases the verified archives and checksums after a `v*` tag push. Use `scripts/build-release.ps1` for local cross-builds and `scripts/package-release.ps1` on the corresponding platform to reproduce a release archive.

Before upgrading a running instance, take a SQLite snapshot with `aivemem backup --output snapshot.db --yes`. Stop the old service, start the new binary with the existing data directory and check `aivemem status`. See [backup and restore](../README.md#运维与交付).
