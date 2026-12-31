#!/bin/bash
set -euo pipefail

sync_dir="$HOME/Downloads/movements"
copy_to_dir="$HOME/go/gofit/internal/static/webpage/movement_images"

[ -d "$sync_dir" ] || exit 1
[ -d "$copy_to_dir" ] || exit 1

shopt -s nullglob
for i in "$sync_dir"/*; do
	p="$(basename -- "$i")"
	p="$(printf '%s' "$p" | awk '{print tolower($0)}' | sed 's/_/ /g')"
	filename="$(printf '%s' "$p" | awk '{print $NF}')"
	directory="$(printf '%s' "$p" | sed "s/ $filename$//")"
	destdir="$copy_to_dir/$directory"
	mkdir -p -- "$destdir"
	dest="$destdir/$filename"
	echo "Syncing $i to $dest"
	cp -- "$i" "$dest"
done


