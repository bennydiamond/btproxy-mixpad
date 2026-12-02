#!/bin/sh
# Builds the signed feed with throwaway keys and uses it from a real OpenWrt root file system: a key it does not trust
# and tampered files must be refused, and a router that installed from a file must be able to move onto the feed.
#
#   test/openwrt_feed.sh <openwrt version> <dir with an older btproxy-linux-amd64 package> <dir with the new packages> <new version>
#
# The feed is served over HTTP from inside the container, as there is no certificate to serve HTTPS with. The new
# directory needs btproxy-linux-amd64, btproxy-nobluez-linux-amd64 and luci-app-btproxy. Needs Docker and an x86_64
# host.
set -eu

version=$1
. "$(dirname "$0")/openwrt_lib.sh"
old=$(abspath "$2")
new=$(abspath "$3")
newversion=$4
src=$(abspath "$(dirname "$0")/..")
alpine=$src/contrib/openwrt/alpine.sh

scratch=$(mktemp -d)
work=$(abspath "$scratch")
name=btproxy-feed-test-$$
cleanup() {
	stop_router
	# The containers wrote these as root.
	timed 60 "$alpine" -v "$work:/work" -- sh -c 'rm -rf /work/* /work/.[!.]*' >/dev/null 2>&1 || true
	rm -rf "$scratch" 2>/dev/null || true
}
trap cleanup EXIT

# The feed, as the release workflow builds it.
if [ "$pkg" = opkg ]; then
	MSYS_NO_PATHCONV=1 docker run --rm --entrypoint /bin/sh -v "$src:/src:ro" -v "$new:/pkg:ro" -v "$work:/work" \
		"openwrt/rootfs:x86_64-$version" -c "
			set -e
			usign -G -s /work/key.sec -p /work/key.pub
			/src/contrib/openwrt/feed.sh opkg $newversion /pkg /work/feed /work/key.sec"
else
	"$alpine" -v "$src:/src:ro" -v "$new:/pkg:ro" -v "$work:/work" -- sh -c "
		set -e
		apk add -q openssl
		openssl ecparam -name prime256v1 -genkey -noout -out /work/key.sec
		openssl ec -in /work/key.sec -pubout -out /work/key.pub 2>/dev/null
		/src/contrib/openwrt/feed.sh apk $newversion /pkg /work/feed /work/key.sec"
fi

# A router with the feed on its own web server.
boot_router -v "$old:/pkg/old:ro" -v "$work:/work"
run 'mkdir -p /www/feed; cp -r /work/feed/* /www/feed/; uhttpd -p 127.0.0.1:8000 -h /www'
sleep 1

# Moves from btproxy to btproxy-nobluez and back with the package manager's add command alone. The two replace each
# other: the LuCI page, which depends on btproxy, stays installed, the settings stay, and an upgrade does not swap the
# package back. Ends as it started, with btproxy installed and the LuCI page not.
switch_variants() {
	# btproxy by that name, not a package that provides it.
	if [ "$pkg" = opkg ]; then
		btproxy_installed() { run 'opkg list-installed | grep -q "^btproxy - "'; }
	else
		btproxy_installed() { run 'apk list -I | grep -q "^btproxy-[0-9]"'; }
	fi
	pkg_add luci-app-btproxy >/dev/null 2>&1 || fail "installing the LuCI page from the feed"
	run 'uci set btproxy.main.name=switch-test && uci commit btproxy' || fail "changing a setting"

	said=$(pkg_add btproxy-nobluez 2>&1) || fail "switching to btproxy-nobluez: $said"
	pkg_installed btproxy-nobluez || fail "btproxy-nobluez is not installed after switching to it"
	if btproxy_installed; then fail "btproxy is still installed beside btproxy-nobluez"; fi
	pkg_installed luci-app-btproxy || fail "switching to btproxy-nobluez removed the LuCI page"
	run '/usr/bin/btproxy -h 2>&1 | grep -q "default \"kernel\""' || fail "the binary is not the one without BlueZ"
	[ "$(run 'uci -q get btproxy.main.name')" = switch-test ] || fail "switching to btproxy-nobluez lost the settings"
	run '/etc/init.d/btproxy enabled' || fail "the service is not enabled after switching to btproxy-nobluez"

	pkg_update >/dev/null 2>&1 || true
	said=$(run "$pkg upgrade btproxy-nobluez luci-app-btproxy 2>&1") || fail "upgrading with btproxy-nobluez installed: $said"
	pkg_installed btproxy-nobluez || fail "an upgrade swapped btproxy-nobluez back"

	# Back the way the README says: the LuCI page depends on btproxy, so opkg has to be told to remove its provider.
	if [ "$pkg" = opkg ]; then
		back="opkg remove --force-depends btproxy-nobluez && opkg install btproxy"
		state="opkg list-installed | grep btproxy"
	else
		back="apk del btproxy-nobluez && apk add btproxy"
		state="cat /etc/apk/world; apk list -I | grep btproxy"
	fi
	said=$(run "$back" 2>&1) || fail "switching back to btproxy: $said"
	btproxy_installed || fail "btproxy is not installed after switching back: $said; now: $(run "$state" 2>&1)"
	if pkg_installed btproxy-nobluez; then fail "btproxy-nobluez is still installed beside btproxy"; fi
	pkg_installed luci-app-btproxy || fail "switching back to btproxy removed the LuCI page"
	run '/usr/bin/btproxy -h 2>&1 | grep -q "default \"auto\""' || fail "the binary is not the one with BlueZ"
	[ "$(run 'uci -q get btproxy.main.name')" = switch-test ] || fail "switching back to btproxy lost the settings"

	pkg_remove luci-app-btproxy >/dev/null 2>&1 || fail "removing the LuCI page"
}

# Changes one byte in the middle of a file on the web server, and keeps the original to put back.
flip() {
	run "f=$1; cp \$f /tmp/original; size=\$(wc -c < \$f); { head -c \$((size / 2)) /tmp/original; printf Z; tail -c +\$((size / 2 + 2)) /tmp/original; } > \$f; ! cmp -s \$f /tmp/original"
}
restore() { run "cp /tmp/original $1"; }

if [ "$pkg" = opkg ]; then
	feed=/www/feed/opkg/amd64
	run 'echo "src/gz btproxy http://127.0.0.1:8000/feed/opkg/amd64" > /etc/opkg/customfeeds.conf'

	pkg_update >/dev/null 2>&1 || true
	if run 'opkg list | grep -q "^btproxy "'; then fail "listed the feed with no trusted key"; fi

	run 'cp /work/key.pub /etc/opkg/keys/$(usign -F -p /work/key.pub)'
	pkg_update >/dev/null 2>&1 || true
	run "opkg list | grep -q '^btproxy - $newversion-1'" || fail "the feed does not offer the new version with its key trusted"
	run "opkg list | grep -q '^luci-app-btproxy - $newversion-1'" || fail "the feed does not offer the LuCI page"
	run "opkg list | grep -q '^btproxy-nobluez - $newversion-1'" || fail "the feed does not offer btproxy-nobluez"

	said=$(pkg_install /pkg/old/btproxy-linux-amd64.ipk 2>&1) || fail "installing the older package from a file: $said"
	run 'opkg upgrade btproxy' >/dev/null 2>&1 || fail "upgrading from the feed"
	run "opkg list-installed | grep -q '^btproxy - $newversion-1'" || fail "the upgrade did not reach the new version"
	run 'opkg install --noaction luci-app-btproxy 2>&1 | grep -q "Installing luci-app-btproxy"' || fail "cannot install the LuCI page from the feed"
	switch_variants

	run '/etc/init.d/btproxy stop; opkg remove btproxy' >/dev/null 2>&1
	flip "$feed/btproxy.ipk"
	if pkg_add btproxy >/dev/null 2>&1; then fail "installed a tampered package"; fi
	if run 'opkg list-installed | grep -q "^btproxy "'; then fail "a tampered package ended up installed"; fi
	restore "$feed/btproxy.ipk"

	run "sed -i 's/^Description: .*/Description: tampered/' $feed/Packages; gzip -9nc $feed/Packages > $feed/Packages.gz"
	pkg_update >/dev/null 2>&1 || true
	if run 'opkg list | grep -q tampered'; then fail "believed a tampered index"; fi
else
	feed=/www/feed/apk/amd64
	apkversion=$(echo "$newversion" | tr - _)
	run 'echo "http://127.0.0.1:8000/feed/apk/amd64/packages.adb" >> /etc/apk/repositories.d/customfeeds.list'

	pkg_update >/dev/null 2>&1 || true
	if run 'apk search -e btproxy 2>/dev/null | grep -q btproxy'; then fail "listed the feed with no trusted key"; fi

	run 'cp /work/key.pub /etc/apk/keys/btproxy.pem'
	pkg_update >/dev/null 2>&1 || true
	run "apk search -e btproxy | grep -q '^btproxy-$apkversion-r1'" || fail "the feed does not offer the new version with its key trusted"
	run "apk search -e luci-app-btproxy | grep -q '^luci-app-btproxy-$apkversion-r1'" || fail "the feed does not offer the LuCI page"
	run "apk search -e btproxy-nobluez | grep -q '^btproxy-nobluez-$apkversion-r1'" || fail "the feed does not offer btproxy-nobluez"

	# A file install pins that file in /etc/apk/world, so moving onto the feed takes both of these commands.
	pkg_install /pkg/old/btproxy-linux-amd64.apk >/dev/null 2>&1 || fail "installing the older package from a file"
	run 'apk add btproxy && apk upgrade btproxy' >/dev/null 2>&1 || fail "moving onto the feed"
	run "apk list -I | grep -q '^btproxy-$apkversion-r1'" || fail "the upgrade did not reach the new version"
	run 'apk add --simulate luci-app-btproxy 2>&1 | grep -q "Installing luci-app-btproxy"' || fail "cannot install the LuCI page from the feed"
	switch_variants

	run '/etc/init.d/btproxy stop; apk del btproxy' >/dev/null 2>&1
	package=$feed/btproxy-$apkversion-r1.apk
	flip "$package"
	if pkg_add btproxy >/dev/null 2>&1; then fail "installed a tampered package"; fi
	if run 'apk list -I | grep -q "^btproxy-"'; then fail "a tampered package ended up installed"; fi
	restore "$package"

	# A valid package, but not the one the index lists.
	run "cp $package /tmp/original; cp /pkg/old/btproxy-linux-amd64.apk $package"
	if pkg_add btproxy >/dev/null 2>&1; then fail "installed a package the index does not list"; fi
	restore "$package"

	flip "$feed/packages.adb"
	# The message depends on what the changed byte hit, such as "UNTRUSTED signature" or "ADB block error".
	said=$(run 'apk update 2>&1' || true)
	case $said in
	*"WARNING: updating"*127.0.0.1:8000*) ;;
	*) fail "believed a tampered index: $said" ;;
	esac
fi

echo "PASS: signed feed on OpenWrt $version ($pkg)"
