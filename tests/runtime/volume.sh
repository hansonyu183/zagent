#!/bin/sh
# Run as root on a disposable Linux Docker host. Do not overwrite an existing disk.
set -eu
id=$1
size=$2
case "$id" in ''|*[!a-z0-9_-]*) exit 1;; esac
case "$size" in ''|*[!0-9]*) exit 1;; esac
base=/var/lib/zagent-disks
mkdir -p "$base"
mkdir -m 700 "$base/$id"
disk=$base/$id/data
truncate -s "${size}M" "$disk"
mkfs.ext4 -q -m 0 "$disk"
loop=$(losetup --find --show "$disk")
uuid=$(blkid -s UUID -o value "$loop")
udevadm settle
device=/dev/disk/by-uuid/$uuid
test "$device" -ef "$loop"
docker volume create --driver local --opt type=ext4 --opt device="$device" --opt o=nodev,nosuid \
 --label "com.zagent.agent=$id" --label "com.zagent.diskMiB=$size" "za-data-$id"
