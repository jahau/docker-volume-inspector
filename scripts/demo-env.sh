#!/usr/bin/env bash
# Creates or removes a small, disposable demo environment for
# docker-volume-inspector:
#   scripts/demo-env.sh up     create demo containers and volumes
#   scripts/demo-env.sh down   remove them again
#
# Every container and volume it creates carries the label
# io.github.jahau.dvi.demo=1, and "down" removes only objects with that label.
# Use a throwaway Docker daemon (a CI runner, a VM, a fresh Docker Desktop)
# if you are unsure. The inspector itself never needs this script.
set -euo pipefail

label="io.github.jahau.dvi.demo=1"
image="busybox:1.37"
compose=(--label com.docker.compose.project=demo)

down() {
	ids="$(docker ps -aq --filter "label=$label")"
	if [ -n "$ids" ]; then docker rm -f $ids >/dev/null; fi
	vols="$(docker volume ls -q --filter "label=$label")"
	if [ -n "$vols" ]; then docker volume rm $vols >/dev/null; fi
	echo "demo environment removed"
}

up() {
	docker pull -q "$image" >/dev/null
	docker volume create --label "$label" "${compose[@]}" --label com.docker.compose.volume=db demo_db >/dev/null
	docker volume create --label "$label" "${compose[@]}" --label com.docker.compose.volume=uploads demo_uploads >/dev/null
	docker volume create --label "$label" demo_old_cache >/dev/null
	docker volume create --label "$label" demo_reports >/dev/null
	# A volume with a generated 64-hex-digit name, like an anonymous volume.
	docker volume create --label "$label" >/dev/null

	# Running database-like container writing 8 MiB, plus a stopped backup job.
	docker run -d --label "$label" "${compose[@]}" --label com.docker.compose.service=db --name demo-db-1 \
		-v demo_db:/var/lib/data "$image" sh -c 'head -c 8388608 /dev/zero > /var/lib/data/table && sleep 86400' >/dev/null
	docker run --label "$label" "${compose[@]}" --label com.docker.compose.service=backup --name demo-backup-1 \
		-v demo_db:/backup:ro "$image" true
	# A web container that has exited: its volume is referenced only by a stopped container.
	docker run --label "$label" "${compose[@]}" --label com.docker.compose.service=web --name demo-web-1 \
		-v demo_uploads:/app/uploads "$image" sh -c 'head -c 1048576 /dev/zero > /app/uploads/logo.bin'
	# A container that bind-mounts a volume's directory (Docker does not count this).
	mp="$(docker volume inspect -f '{{.Mountpoint}}' demo_reports)"
	docker run -d --label "$label" --name demo-reporter -v "$mp:/reports" "$image" sleep 86400 >/dev/null
	# Leftover data in an unreferenced volume.
	docker run --rm --label "$label" -v demo_old_cache:/c "$image" sh -c 'head -c 65536 /dev/zero > /c/blob'
	sleep 2
	echo "demo environment ready (remove it with: scripts/demo-env.sh down)"
}

case "${1:-}" in
up) up ;;
down) down ;;
*)
	echo "usage: $0 up|down" >&2
	exit 2
	;;
esac
