# Copyright 2026 Gentoo Authors
# Distributed under the terms of the GNU General Public License v2

EAPI=8

inherit unpacker xdg

DESCRIPTION="Desktop app for Kubetail, a real-time logging dashboard for Kubernetes"

HOMEPAGE="https://github.com/kubetail-org/kubetail"

SRC_URI="
	amd64? ( https://github.com/kubetail-org/kubetail/releases/download/desktop%2Fv${PV}/kubetail-desktop-${PV}-linux-amd64.deb )
	arm64? ( https://github.com/kubetail-org/kubetail/releases/download/desktop%2Fv${PV}/kubetail-desktop-${PV}-linux-arm64.deb )
"

S="${WORKDIR}"

LICENSE="Apache-2.0 BSD GPL-2+ LGPL-2+"
# The crates' and Go modules' licenses
LICENSE+="
	Apache-2.0-with-LLVM-exceptions CDLA-Permissive-2.0 ISC MIT MPL-2.0
	Unicode-3.0 ZLIB public-domain
"

SLOT="0"

KEYWORDS="~amd64 ~arm64"

RESTRICT="strip"

# A library linked by kubetail-desktop, bwrap or pasta, and the tray's
# libayatana-appindicator, which the app loads at run time.
RDEPEND="
	dev-libs/glib:2
	dev-libs/libayatana-appindicator
	net-libs/libsoup:3.0
	net-libs/webkit-gtk:4.1
	sys-apps/dbus
	sys-libs/libcap
	x11-libs/cairo
	x11-libs/gdk-pixbuf:2
	x11-libs/gtk+:3
	!dev-util/kubetail-desktop
"

QA_PREBUILT="*"

src_install() {
	# Gentoo restricts no unprivileged user namespaces, so nothing loads the
	# .deb's AppArmor profiles here.
	rm -r usr/lib/kubetail-desktop/apparmor \
		usr/share/doc/kubetail-desktop/apparmor-LICENSE || die

	cp -a usr "${ED}" || die

	# Tells the app a package manager owns this install, so it makes no update check.
	insinto /usr/lib/kubetail-desktop
	newins - install-channel <<<"guru:${CATEGORY}/${PN}"
}
