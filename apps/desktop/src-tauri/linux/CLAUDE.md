# src-tauri/linux — what the Linux packages carry

Kubetail's own bwrap and pasta, the AppArmor profiles that confine them, the `.deb`'s maintainer scripts, and the source archive the release ships. Also owns `licenses/` and the `scripts/` that build or check what the packages carry. The sandbox that runs these programs is in [`sidecar/CLAUDE.md`](../../sidecar/CLAUDE.md).

## The programs

- **bwrap**, at `/usr/lib/kubetail-desktop/bwrap`, is the sidecar's sandbox. `make build-desktop-bwrap` builds a pinned, SHA-256-checked bubblewrap into this folder (git-ignored). The release runs it on the bundle job's own runner before `tauri build`, so bwrap links the app's glibc; it links `libcap`, which the packages depend on. **bwrap is never setuid.** → [ADR: Kubetail ships its own bwrap](../../docs/adr/2026-09-28-kubetail-ships-its-own-bwrap.md).
- **pasta**, at `/usr/lib/kubetail-desktop/pasta`, gives a sandboxed run the internet. `make build-desktop-pasta` builds a pinned, SHA-256-checked passt snapshot into this folder as `pasta` (passt runs as pasta by its name), with no AVX2 build; the release builds it beside bwrap. → [ADR: Kubetail ships its own pasta](../../docs/adr/2026-10-04-kubetail-ships-its-own-pasta.md).
- **`make build-desktop-linux-packages` bundles both packages** from the prebuilt sidecar, bwrap and pasta, for the release and `packages-desktop.yml`, which installs them with each distro's manager on Debian, Ubuntu, Fedora and openSUSE, failing on a library `ldd` cannot find. RHEL 9 is unsupported. → [ADR](../../docs/adr/2026-12-04-the-linux-packages-do-not-support-rhel-9.md) **The rpm requires its libraries by soname** (`libcap.so.2()(64bit)`): distros name packages differently.
- **Arch gets two AUR packages, finals alone, that install the `.deb`'s files without the AppArmor profiles**: `kubetail-desktop-bin` repackages the `.deb`, and `kubetail-desktop` builds from the vendored source, its `package()` writing each file where the `.deb` has it. Their templates are `.github/ci-config/aur/<package>/`, and each `depends=` names the Arch package of every library the programs link. `packages-desktop.yml` builds both with `scripts/build-aur-package.sh`, fails when their file lists differ, and installs them on Arch. → [ADR](../../docs/adr/2026-12-04-arch-gets-the-app-on-the-aur-from-the-deb-and-from-source.md)
- **The packages are `kubetail-desktop`.** Tauri names the deb's `Package:`, the rpm's `Name:`, the desktop entry and `/usr/lib/<name>/` after `productName`, so `tauri.linux.conf.json` sets its own; `kubetail-desktop.desktop` keeps the entry's `Name=Kubetail`. `the_bundle_takes_the_kubetail_desktop_names` pins them.

## The AppArmor profiles

The `.deb` carries one profile per program. `postinst.sh` loads them, `kubetail-desktop-bwrap` first; `prerm.sh` removes them, `kubetail-desktop-pasta` first. Neither script ever fails the install.

- **`kubetail-desktop-bwrap`** is AppArmor's `bwrap-userns-restrict`, renamed `kubetail_desktop_bwrap`/`kubetail_desktop_unpriv_bwrap` and attached to `/usr/lib/kubetail-desktop/bwrap`.
- **`kubetail-desktop-pasta`** is passt's own `usr.bin.pasta` with its abstractions written out, renamed `kubetail_desktop_pasta`. It starts Kubetail's bwrap under `kubetail_desktop_bwrap` (`Px`, so **the bwrap profile must be loaded first**) or the system's (`PUx`).
- **`postinst.sh` loads a profile only where `apparmor_parser`, a running AppArmor and abi 4.0 (`/etc/apparmor.d/abi/4.0`) are present.** A profile the parser cannot read fails `apparmor.service` on every boot.
- **`scripts/check-sandbox-chain.sh` runs the sidecar's sandbox as an ordinary user** on Ubuntu 24.04, with `kernel.apparmor_restrict_unprivileged_userns` at 1: in the release (`check-bundle-linux`), in `packages-desktop.yml` and, on a Go change, in `ci.yml`. `packages-desktop.yml` also runs it in amd64 Lima VMs of Fedora and openSUSE Leap, under SELinux, Debian 13, under AppArmor, and Arch, with the `kubetail-desktop` package and no module, through `scripts/check-linux-sandbox.sh`, which fails unless that module enforces, or, with none, unless unprivileged user namespaces are allowed.

## Sources and licenses

- **The release's one source asset is `kubetail-desktop-<version>-vendored.tar.gz`**, which build farms build from offline: `make build-desktop-vendored-source` bundles `apps/desktop/`, the prebuilt webview, the vendored modules and crates, and the bubblewrap and passt tarballs left here. It is the source their (L)GPL requires. → [ADR](../../docs/adr/2026-12-04-publish-a-vendored-source-archive-for-the-build-farms.md)
- **It is reproducible**: the release fails unless both architectures' archives are byte-equal. `packages-desktop.yml` checks that, then builds the app from it offline. A file the build reads outside `apps/desktop/` is added to `build-vendored-source.sh`.
- **Licenses and notices live in `licenses/`**, committed: each project's license text and `THIRD_PARTY_NOTICES.md`, which names every bundled program's version, copyright lines and source. `tauri.linux.conf.json` installs them in each package.
- **Bumping a pin means updating `licenses/`** (`licenses/README.md`): `make build-desktop-bwrap` and `make build-desktop-pasta` fail when the notices do not name the pinned version or a license differs from the pinned tarball's.
