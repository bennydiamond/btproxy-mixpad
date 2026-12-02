#!/bin/sh
# Copies what the OpenWrt tests install from OpenWrt's own feeds into a local mirror, for a release that has reached
# its end of life: archive.openwrt.org serves those, and its downloads stall now and then for minutes. An archived
# release no longer changes, so CI keeps the mirror in its cache. Other releases need no mirror, and this does nothing.
#
#   test/openwrt_mirror.sh <openwrt version> <mirror dir>
#
# The mirror holds <mirror dir>/<version>/<feed>/ for each feed in the release's distfeeds.conf: the feed's index and
# signature as published, and the packages the tests need. boot_router() in openwrt_lib.sh points the router at it
# when $OPENWRT_MIRROR is set. A package missing from it fails the test at once, as an unknown package, instead of
# hanging: add what it needs to $roots. Needs Docker and an x86_64 host.
set -eu

version=$1
. "$(dirname "$0")/openwrt_lib.sh"

# The tests install btproxy (kmod-bluetooth), the LuCI page (uhttpd, luci-base), and BlueZ, which v0.4.1 depended on.
roots='kmod-bluetooth uhttpd luci-base bluez-daemon'

case $version in
1* | 2[0-3].*) ;;
*)
	echo "OpenWrt $version is served from downloads.openwrt.org: no mirror"
	exit 0
	;;
esac

mkdir -p "$2"
out=$(abspath "$2")/$version
if [ -e "$out/complete" ]; then
	echo "mirror of OpenWrt $version: already complete"
	exit 0
fi

# The image lists its feeds and works out what the roots need beyond what it has: "feed url" for every feed, then
# "feed url filename" for every package to fetch. The download of the indexes is the part that can stall.
list=
for attempt in 1 2 3; do
	if list=$(timed 300 docker run --rm --entrypoint /bin/sh "openwrt/rootfs:x86_64-$version" -c "
		set -e
		mkdir -p /var/lock
		sed -i 's#://downloads.openwrt.org/#://archive.openwrt.org/#' /etc/opkg/distfeeds.conf
		opkg update >/dev/null
		grep '^src/gz ' /etc/opkg/distfeeds.conf | while read -r _ feed url; do echo \"\$feed \$url\"; done
		# What an install would fetch: new packages, and those in the image that the feeds have newer.
		opkg install --noaction $roots >/tmp/plan 2>&1 || { cat /tmp/plan >&2; exit 1; }
		sed -n -e 's/^Installing \([^ ]*\) .*/\1/p' -e 's/^Upgrading \([^ ]*\) .*/\1/p' /tmp/plan | sort -u | while read -r p; do
			grep '^src/gz ' /etc/opkg/distfeeds.conf | while read -r _ feed url; do
				f=\$(gzip -dc /var/opkg-lists/\$feed 2>/dev/null |
					awk -v p=\"\$p\" '/^Package: /{hit = (\$2 == p)} hit && /^Filename: /{print \$2; exit}')
				[ -z \"\$f\" ] || { echo \"\$feed \$url \$f\"; break; }
			done
		done"); then
		break
	fi
	echo "notice: listing the packages for OpenWrt $version failed, attempt $attempt" >&2
	list=
done
[ -n "$list" ] || fail "cannot list the packages to mirror"

fetch() { curl -fsSL --retry 5 --retry-all-errors --connect-timeout 20 --max-time 120 -o "$2" "$1"; }

rm -rf "$out"
echo "$list" | while read -r feed url file; do
	mkdir -p "$out/$feed"
	if [ -z "$file" ]; then
		fetch "$url/Packages.gz" "$out/$feed/Packages.gz" || fail "fetching the index of $feed"
		fetch "$url/Packages.sig" "$out/$feed/Packages.sig" || fail "fetching the signature of $feed"
	else
		mkdir -p "$out/$feed/$(dirname "$file")"
		fetch "$url/$file" "$out/$feed/$file" || fail "fetching $file"
	fi
done
touch "$out/complete"
echo "mirror of OpenWrt $version: $(echo "$list" | awk 'NF == 3' | wc -l) packages in $out"
