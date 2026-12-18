#!/bin/sh
umask 077
IFS= read -r key || exit 1
dir="${1:-$HOME}/.ssh"
file="$dir/authorized_keys"
[ ! -L "$dir" ] && [ ! -L "$file" ] || exit 1
mkdir -p "$dir" && chmod 700 "$dir" || exit 1
if [ -e "$file" ]; then
	[ -f "$file" ] || exit 1
else
	: >"$file" || exit 1
fi
chmod 600 "$file" || exit 1

# 已授权的条目可能限制了这把公钥的用途，保留原条目。
found=$(/usr/bin/awk -v key="$key" '
	! /^[[:space:]]*#/ {
		for (i = 1; i < NF; i++) {
			if ($i " " $(i+1) == key) { print "yes"; exit }
		}
	}' "$file") || exit 1
[ "$found" = yes ] || printf '\n%s\n' "$key" >>"$file"
