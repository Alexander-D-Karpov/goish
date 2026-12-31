#!/bin/sh
# Restores a copy into this compose project: ./scripts/restore.sh backups/goish-....tar
set -eu
cd "$(dirname "$0")/.."
file=${1:?give the backup file}
[ "${2:-}" = "--yes" ] || { echo "This replaces ALL data of this project. Repeat with --yes"; exit 1; }
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
case "$file" in *.gpg) gpg --batch -o "$work/copy.tar" -d "$file" ;; *) cp "$file" "$work/copy.tar" ;; esac
tar -C "$work" -xf "$work/copy.tar"
(cd "$work" && sha256sum -c SHA256SUMS)

docker compose stop app worker
docker compose up -d --wait db
docker compose exec -T db psql -U goish -d postgres -v ON_ERROR_STOP=1 -c 'drop database if exists goish with (force)' -c 'create database goish owner goish'
docker compose exec -T db pg_restore -U goish -d goish --no-owner --exit-on-error < "$work/db.dump"
docker compose run --rm --no-deps migrate
docker compose run --rm -T --no-deps app files import --yes < "$work/files.tar"
# Copies may be older than a sign-out, so every session and token ends here.
docker compose run --rm --no-deps app end-access --yes
docker compose up -d
