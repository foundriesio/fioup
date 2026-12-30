#!/bin/sh
# Simulates a reboot of an OSTree sysroot in fioup's test mode
# (pacman.booted = 0), where the sysroot is not the booted system. Set it as
# the reboot command:
#
#   [bootloader]
#   reboot_command = "/path/to/ostree-simulate-reboot.sh /path/to/sysroot"
#
# It "boots" the deployment that boots next, as after a good reboot. With
# --rollback it keeps the booted one, as a bootloader that rolls back does.
# Either way the boot ID changes, which tells fioup the device rebooted.
#
# With FIOUP_TEST_BOOTENV set (see fake-bootenv.sh), it also updates the boot
# firmware as the bootloader does: if bootupgrade_available is 1, the
# bootfirmware_version of the deployment that boots becomes the current one.
set -eu

rollback=0
if [ "${1:-}" = "--rollback" ]; then
	rollback=1
	shift
fi
sysroot=${1:?usage: $0 [--rollback] <sysroot>}

if [ "$rollback" -eq 0 ]; then
	# The first deployment that `ostree admin status` lists boots next.
	next=$(ostree admin status --sysroot="$sysroot" |
		sed -n 's/^[* ] [^ ]* \([0-9a-f]\{64\}\)\.[0-9][0-9]*.*/\1/p' | head -n 1)
	if [ -z "$next" ]; then
		echo "no deployment in $sysroot" >&2
		exit 1
	fi
	printf '%s\n' "$next" >"$sysroot/fioup-booted"

	env=${FIOUP_TEST_BOOTENV:-}
	if [ -n "$env" ] && [ "$(cat "$env/bootupgrade_available" 2>/dev/null)" = "1" ]; then
		version=$(ostree cat --repo="$sysroot/ostree/repo" "$next" /usr/lib/firmware/version.txt 2>/dev/null |
			sed -n 's/^bootfirmware_version=//p' | head -n 1)
		if [ -n "$version" ]; then
			printf '%s\n' "$version" >"$env/bootfirmware_version"
		fi
		printf '0\n' >"$env/bootupgrade_available"
	fi
fi
cat /proc/sys/kernel/random/uuid >"$sysroot/fioup-boot-id"
