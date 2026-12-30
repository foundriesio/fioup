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
fi
cat /proc/sys/kernel/random/uuid >"$sysroot/fioup-boot-id"
