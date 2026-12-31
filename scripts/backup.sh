#!/bin/sh
# Dumps the database and files, checks the dump and keeps the last 14 copies.
set -eu
cd "$(dirname "$0")/.."
umask 077
dir=${BACKUP_DIR:-backups}
keep=${BACKUP_KEEP:-14}
stamp=$(date -u +%Y%m%dT%H%M%SZ)
mkdir -p "$dir"
work="$dir/.$stamp"
trap 'rm -rf "$work"' EXIT
mkdir "$work"

docker compose exec -T db pg_dump -U goish -Fc goish > "$work/db.dump"
docker compose exec -T db pg_restore --list < "$work/db.dump" | grep -q "TABLE DATA public issues"
docker compose run --rm -T --no-deps app files export > "$work/files.tar"
(cd "$work" && sha256sum db.dump files.tar > SHA256SUMS)
tar -C "$work" -cf "$dir/goish-$stamp.tar" db.dump files.tar SHA256SUMS

if [ -n "${BACKUP_GPG_RECIPIENT:-}" ]; then
  gpg --batch --yes --trust-model always -r "$BACKUP_GPG_RECIPIENT" -o "$dir/goish-$stamp.tar.gpg" -e "$dir/goish-$stamp.tar"
  rm "$dir/goish-$stamp.tar"
fi
ls -1t "$dir"/goish-*.tar* 2>/dev/null | tail -n +"$((keep + 1))" | xargs -r rm --

docker compose run --rm -T --no-deps app note-backup
ls "$dir/goish-$stamp".tar*
