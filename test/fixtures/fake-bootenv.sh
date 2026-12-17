#!/bin/sh
# A fake bootloader environment for tests: it stands in for the tools fioup
# runs for each rollback mode (fw_printenv/fw_setenv, fiovb_printenv/
# fiovb_setenv, fioefi_printenv/fioefi_setenv), so tests never touch a real
# one. Each variable is a file in $FIOUP_TEST_BOOTENV.
#
#   fake-bootenv.sh install <bin dir>   links the tools to this script
#
# Put <bin dir> first in PATH and set FIOUP_TEST_BOOTENV. The fioefi tools
# also save FIO_OSTREE_TARGET_SYSROOT in $FIOUP_TEST_BOOTENV/.target_sysroot.
set -eu

tool=$(basename "$0")

if [ "$tool" = "fake-bootenv.sh" ]; then
	[ "${1:-}" = "install" ] || { echo "usage: $0 install <bin dir>" >&2; exit 2; }
	bin=${2:?usage: $0 install <bin dir>}
	mkdir -p "$bin"
	self=$(cd "$(dirname "$0")" && pwd)/fake-bootenv.sh
	for t in fw_printenv fw_setenv fiovb_printenv fiovb_setenv fioefi_printenv fioefi_setenv; do
		ln -sf "$self" "$bin/$t"
	done
	exit 0
fi

env=${FIOUP_TEST_BOOTENV:?FIOUP_TEST_BOOTENV is not set}
mkdir -p "$env"

case "$tool" in
fioefi_*)
	printf '%s\n' "${FIO_OSTREE_TARGET_SYSROOT:-}" >"$env/.target_sysroot"
	;;
esac

case "$tool" in
fw_printenv | fiovb_printenv | fioefi_printenv)
	# fw_printenv -n prints the value alone, as the other tools do.
	[ "${1:-}" = "-n" ] && shift
	name=${1:?usage: $tool [-n] <name>}
	if [ ! -f "$env/$name" ]; then
		echo "## Error: \"$name\" not defined" >&2
		exit 1
	fi
	cat "$env/$name"
	;;
fw_setenv | fiovb_setenv | fioefi_setenv)
	name=${1:?usage: $tool <name> [value]}
	if [ $# -lt 2 ]; then
		rm -f "$env/$name"
	else
		printf '%s\n' "$2" >"$env/$name"
	fi
	;;
*)
	echo "unknown tool $tool" >&2
	exit 2
	;;
esac
