#!/usr/bin/env bash
# Builds Syncopate, then offers to package it as .deb and .rpm and to install
# the package that suits this system. Nothing is installed without asking.
set -euo pipefail
umask 022
cd -- "$(dirname -- "${BASH_SOURCE[0]}")"

VERSION=${VERSION:-0.2.0}
MAINTAINER=${MAINTAINER:-Local build <root@localhost>}
OUT=$PWD/dist
SUMMARY="Copy directory trees with rsync and watch the progress"
DESCRIPTION="Syncopate is a terminal front end to rsync for copying large directory trees
to a local disk. It checks the destination, shows the progress of the whole
copy, and can be interrupted and continued."

usage() {
	cat <<-EOF
	Usage: ./quickstart.sh

	Builds syncopate in dist/, then offers to create a .deb and an .rpm package
	and to install the one that matches this system. Without a terminal to ask
	on, it only builds.

	Environment: VERSION (now $VERSION), MAINTAINER (now $MAINTAINER)
	EOF
}

say() { printf '\n==> %s\n' "$*"; }
die() { printf 'quickstart: %s\n' "$*" >&2; exit 1; }
have() { command -v "$1" >/dev/null 2>&1; }

# ask QUESTION: succeeds only on an explicit yes.
ask() {
	local answer
	[[ -t 0 && -t 1 ]] || return 1
	read -r -p "$1 [y/N] " answer || return 1
	[[ $answer == [yY] || $answer == [yY][eE][sS] ]]
}

as_root() {
	if ((EUID == 0)); then
		"$@"
	elif have sudo; then
		sudo -- "$@"
	else
		die "installing needs root, and sudo is not available; as root, run: $*"
	fi
}

# The package manager that manages this system. Having dpkg or rpm is not
# enough, since each can be installed on the other's systems; it has to know
# itself as an installed package.
system_format() {
	if have dpkg-query && dpkg-query -W dpkg >/dev/null 2>&1; then
		echo deb
	elif have rpm && rpm -q rpm >/dev/null 2>&1; then
		echo rpm
	fi
}

# stage ROOT: lays out the files both packages contain.
stage() {
	install -Dm755 "$OUT/syncopate" "$1/usr/bin/syncopate"
	install -Dm644 README.md "$1/usr/share/doc/syncopate/README.md"
	install -Dm644 LICENSE "$1/usr/share/doc/syncopate/copyright"
}

make_deb() {
	local root=$WORK/deb arch size
	arch=$(go env GOARCH)
	case $arch in
		386) arch=i386 ;;
		arm) arch=armhf ;;
		ppc64le) arch=ppc64el ;;
	esac
	DEB=$OUT/syncopate_${VERSION}_$arch.deb
	stage "$root"
	size=$(du -sk "$root/usr" | cut -f1)
	mkdir "$root/DEBIAN"
	{
		printf '%s\n' "Package: syncopate" "Version: $VERSION" "Architecture: $arch" \
			"Maintainer: $MAINTAINER" "Installed-Size: $size" "Depends: rsync (>= 3.1)" \
			"Section: utils" "Priority: optional" "Description: $SUMMARY"
		printf ' %s\n' "${DESCRIPTION//$'\n'/$'\n' }"
	} >"$root/DEBIAN/control"
	dpkg-deb --root-owner-group --build "$root" "$DEB"
}

make_rpm() {
	local root=$WORK/rpmroot top=$WORK/rpmbuild arch
	arch=$(go env GOARCH)
	case $arch in
		amd64) arch=x86_64 ;;
		arm64) arch=aarch64 ;;
		386) arch=i686 ;;
		arm) arch=armv7hl ;;
	esac
	RPM=$OUT/syncopate-$VERSION-1.$arch.rpm
	stage "$root"
	mkdir -p "$top"
	# The binary is ready: turn off the steps that would rework it.
	cat >"$top/syncopate.spec" <<-EOF
	%global debug_package %{nil}
	%global __os_install_post %{nil}
	%global _build_id_links none
	Name: syncopate
	Version: $VERSION
	Release: 1
	Summary: $SUMMARY
	License: MIT
	Packager: $MAINTAINER
	Requires: rsync >= 3.1

	%description
	$DESCRIPTION

	%install
	mkdir -p "%{buildroot}"
	cp -a "$root/." "%{buildroot}/"

	%files
	%defattr(-,root,root,-)
	/usr/bin/syncopate
	%dir /usr/share/doc/syncopate
	%doc /usr/share/doc/syncopate/README.md
	%license /usr/share/doc/syncopate/copyright
	EOF
	rpmbuild -bb --quiet --target "$arch" --define "_topdir $top" \
		--define "_rpmdir $OUT" --define "_rpmfilename syncopate-$VERSION-1.$arch.rpm" \
		"$top/syncopate.spec"
}

install_deb() {
	if have apt-get; then
		as_root apt-get install --reinstall "$DEB"
	else
		as_root dpkg -i "$DEB"
	fi
}

install_rpm() {
	if have dnf; then
		as_root dnf install "$RPM"
	elif have zypper; then
		as_root zypper install --allow-unsigned-rpm "$RPM"
	elif have yum; then
		as_root yum install "$RPM"
	else
		as_root rpm -U --replacepkgs "$RPM"
	fi
}

case ${1-} in
	-h | --help) usage; exit 0 ;;
	"") ;;
	*) usage >&2; exit 2 ;;
esac

# Valid in both formats, where "-" separates the package's own revision.
[[ $VERSION =~ ^[0-9][A-Za-z0-9.+~]*$ ]] ||
	die "VERSION must start with a digit and use only letters, digits and . + ~"
[[ $(uname -s) == Linux ]] || die "Syncopate needs Linux"
have go || die "Go is not installed: see https://go.dev/doc/install (go.mod says which version)"
have rsync || echo "Note: rsync is not installed; Syncopate needs it to run."

say "Building syncopate $VERSION"
mkdir -p "$OUT"
# Static, so that the packages work whatever the distribution's libc.
CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags "-s -w -X main.version=$VERSION" -o "$OUT/syncopate" .
echo "Built $OUT/syncopate"

WORK=$(mktemp -d)
trap 'rm -rf -- "$WORK"' EXIT
FORMAT=$(system_format)
DEB='' RPM=''

echo
if ask "Create a .deb package (Debian, Ubuntu, Mint…)?"; then
	if have dpkg-deb; then
		make_deb
		echo "Created $DEB"
	else
		echo "Skipped: this needs dpkg-deb, from your distribution's dpkg package."
	fi
fi
if ask "Create an .rpm package (Fedora, RHEL, openSUSE…)?"; then
	if have rpmbuild; then
		make_rpm
		echo "Created $RPM"
	elif [[ $FORMAT == deb ]]; then
		echo "Skipped: this needs rpmbuild. Install it with: sudo apt install rpm"
	else
		echo "Skipped: this needs rpmbuild, from the rpm-build package."
	fi
fi

if [[ $FORMAT == deb && -n $DEB ]] && ask "Install $(basename "$DEB") on this system?"; then
	install_deb
	say "Installed. Try: syncopate --help"
elif [[ $FORMAT == rpm && -n $RPM ]] && ask "Install $(basename "$RPM") on this system?"; then
	install_rpm
	say "Installed. Try: syncopate --help"
else
	say "Done. To run it from here: $OUT/syncopate SOURCE DESTINATION"
fi
