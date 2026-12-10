# MoyeOS image build dependencies

What `image/build-disk-image.sh` (qcow2 + root partition image) and
`image/build-iso-1.0.sh` (install ISO) need, what is pinned, and how
the build caches behave. Both scripts check their inputs up front and
fail with a named missing item instead of producing a broken image.

## Host tools

Run as root on a Debian/Ubuntu amd64 host (the rootfs work dir must be
on a filesystem that allows `chown` to system uids; `/root` by
default). Package names are Debian's:

```bash
apt-get install -y debootstrap qemu-utils fdisk e2fsprogs dosfstools \
  mtools xorriso python3 gzip curl tar coreutils util-linux
```

| Tool | Used by | Debian package |
| --- | --- | --- |
| `debootstrap` | disk image | debootstrap |
| `qemu-img` | disk image | qemu-utils |
| `sfdisk` | disk image | fdisk |
| `mkfs.ext4`, `e2fsck`, `resize2fs` | both | e2fsprogs |
| `mkfs.vfat` | disk image | dosfstools |
| `mcopy`, `mmd` | disk image | mtools |
| `xorriso` | ISO | xorriso |
| `python3` | both | python3 |
| `gzip`, `tar`, `curl` | ISO / fetch-cores | gzip, tar, curl |
| `sha256sum`, `truncate`, `install`, `stat`, `chroot` | both | coreutils |
| `mount`, `umount` | disk image | util-linux |

Network access is needed for `debootstrap`/apt inside the rootfs
(Debian trixie from the USTC mirror hard-coded in
`build-disk-image.sh`) and for `fetch-cores.sh` (GitHub releases).
The ISO build itself and the installer are offline.

## Prebuilt inputs (must exist before building)

These are built by their own toolchains, not by the image scripts;
the disk builder verifies each one exists and fails otherwise:

```text
dist/moyeos-panel                     panel binary
dist/moyeos-netd                      netd binary
center/src-tauri/target/release/moyeos-center
deploy/moyeos-{panel,netd,dnsmasq,nftables}.service
apps/<app>/{manifest.json,icon.png,<app>}   for hello + 4 managers
apps/moyeos-center/{manifest.json,icon.png}
disk-build/root.img                   (ISO build only, from the disk builder)
```

## Pinned third-party cores

Mihomo and AdGuard Home are not in the repo. Fetch them once (and
after every pin bump) with:

```bash
image/fetch-cores.sh            # into ../cores (or $MOYEOS_CORES_DIR)
image/fetch-cores.sh --verify   # check only, no network
```

`image/fetch-cores.sh` is the single source of the pins; both the
downloaded archive and the extracted binary must match the pinned
SHA256 or nothing is installed:

| Core | Version | Upstream asset | Binary SHA256 |
| --- | --- | --- | --- |
| Mihomo | v1.19.34 | `mihomo-linux-amd64-compatible-v1.19.34.gz` (MetaCubeX/mihomo) | `5b6644c487e5dffae86b0e0e9bb5cec445579a3a9d03977c09576fee2aeefc01` |
| AdGuard Home | v1.0.2 | `AdGuardHome_linux_amd64.tar.gz` (AdguardTeam/AdGuardHome) | `0efd9ef6ab5e87568ce9d52553cb827d83361a287e82b43376efdd84a81f1ab2` |

Note the Mihomo asset is the **compatible** amd64 build, not the
default `mihomo-linux-amd64-…` one; they are different binaries.
The pins were verified on 2026-12-10 against the binaries that
shipped in MoyeOS 1.0.x and a fresh upstream download of each asset.

`build-disk-image.sh` runs `fetch-cores.sh --verify` before building
and again against the finished/cached rootfs: a missing or mismatched
core fails the build. There is no "skip the core" path. To bump a
core, change version + both hashes in `fetch-cores.sh`, run it with
`--force`, update this table, and re-test the managers.

`wg`/`wg-quick`/`traceroute` are **not** fetched cores: the rootfs
installs them from Debian (`wireguard-tools`, `traceroute` apt
packages in `build-disk-image.sh`).

## Pinned Debian installer base (ISO)

`build-iso-1.0.sh` remasters the official netinst ISO and verifies
its SHA256 before touching it:

```text
debian-13.8.0-amd64-netinst.iso
SHA256 3770c7a54890f7574a68a8b402e553806a81d6bccfb379554caad3a9a857931e
```

Default location `../iso-build/` (override `MOYEOS_NETINST`). Using a
different netinst requires setting `MOYEOS_NETINST_SHA256` to that
ISO's hash explicitly; bump `DEBIAN_NETINST_VERSION` +
`DEBIAN_NETINST_SHA256` in the script for a permanent move, and
re-test a full install (preseed/initrd layout can change).

The ISO also carries `moyeos/root.img.gz.sha256`, generated from the
exact compressed root image packed into that ISO.
`image/install-rootfs.sh` verifies it (plus `gzip -t`) **before**
overwriting the target disk, and fails the install on any mismatch,
on missing key binaries in the written rootfs, on fstab/UUID/grub.cfg
inconsistencies, and on BIOS or UEFI `grub-install` failure.

## Clean builds and caches

```bash
MOYEOS_CLEAN=1 image/build-disk-image.sh   # drop cached rootfs work dir
MOYEOS_CLEAN=1 image/build-iso-1.0.sh      # drop cached root.img.gz + iso-root
```

Cache behaviour, explicitly:

- Disk builder: `$MOYEOS_WORK/.debootstrap-done` and `.rootfs-done`
  make the rootfs stage a no-op on re-runs, keyed on nothing. The
  builder fingerprints its inputs (script, panel, netd, center,
  cores) into `.inputs-fingerprint` and warns when a cached rootfs
  was built from different inputs; `MOYEOS_STRICT_CACHE=1` turns that
  warning into a failure. App-bundle or apt-package-list changes are
  **not** in the fingerprint. For a release image, build clean.
- ISO builder: `root.img.gz` is reused only when the fingerprint
  (size + mtime) of the current `root.img` matches the one recorded
  when it was compressed, so a rebuilt root image always recompresses.
  `MOYEOS_CLEAN=1` forces it regardless.
- `fetch-cores.sh` skips cores that already match their pins;
  `--force` re-downloads and re-verifies.

## Not pinned (known limits)

- Debian rootfs packages come from the trixie suite on the USTC
  mirror at build time; individual package versions are not pinned,
  so two clean builds on different days can differ.
- The panel/netd/center/app binaries are inputs, not built here;
  their toolchains and versions are out of scope for this document.
