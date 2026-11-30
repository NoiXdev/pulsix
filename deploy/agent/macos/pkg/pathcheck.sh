# shellcheck shell=sh
# pathcheck.sh — sourced by the package's postinstall (backlog 3.137c,
# review finding 4). install.sh carries the same functions, and
# scripts/root-path-test.sh keeps them identical.
#
# root_only_path <dir> [<uid>]: every component from <dir> up to / is a
# real directory (no symbolic link) owned by root, or by <uid> when given
# (tests only), that neither its group nor others may write. A root daemon
# started from a binary below such a path cannot be swapped by anyone but
# root; /usr/local/bin fails it on Macs where Homebrew owns it.
root_only_path() {
	rop_path="$1"
	rop_uid="${2:-0}"
	while :; do
		if [ -L "$rop_path" ] || [ ! -d "$rop_path" ]; then
			echo "$rop_path is not a real directory" >&2
			return 1
		fi
		case "$(uname -s)" in
		Darwin) rop_om="$(stat -f '%u %Lp' "$rop_path" 2> /dev/null)" || return 1 ;;
		*) rop_om="$(stat -c '%u %a' "$rop_path" 2> /dev/null)" || return 1 ;;
		esac
		rop_owner="${rop_om% *}"
		rop_mode="${rop_om#* }"
		if [ "$rop_owner" != 0 ] && [ "$rop_owner" != "$rop_uid" ]; then
			echo "$rop_path belongs to uid $rop_owner, not root" >&2
			return 1
		fi
		rop_other="${rop_mode#"${rop_mode%?}"}"
		rop_group="${rop_mode%?}"
		rop_group="${rop_group#"${rop_group%?}"}"
		case "$rop_group$rop_other" in
		*[2367]*)
			echo "$rop_path can be written by its group or others (mode $rop_mode)" >&2
			return 1
			;;
		esac
		[ "$rop_path" != / ] || return 0
		rop_path="$(dirname "$rop_path")"
	done
}

# make_root_dir <dir>: make <dir> a root:wheel 0755 directory that passes
# root_only_path (backlog 7.125). A symbolic link at <dir> is refused
# before anything changes, and <dir>'s parent must pass root_only_path
# first, so nobody but root can swap a link in before the chown and
# chmod.
make_root_dir() {
	if [ -L "$1" ]; then
		echo "$1 is a symbolic link" >&2
		return 1
	fi
	root_only_path "$(dirname "$1")" || return 1
	mkdir -p "$1" || return 1
	if [ -L "$1" ] || [ ! -d "$1" ]; then
		echo "$1 is not a real directory" >&2
		return 1
	fi
	chown -h root:wheel "$1" || return 1
	chmod 755 "$1" || return 1
	root_only_path "$1"
}
