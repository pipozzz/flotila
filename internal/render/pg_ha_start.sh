# Starts one member of a postgres database with replicas (the postgres
# task's entrypoint). role.env names the primary; every other member is a
# streaming replica of it, cloned with pg_basebackup when its data is not a
# replica of that primary yet (a new member, a former primary, a resync).
# shellcheck disable=SC1091,SC2153 # role.env and primary.env are rendered by Nomad
. /secrets/role.env
ME=$NOMAD_GROUP_NAME
PRIMARY=${PRIMARY:-db}
SLOT=flotila_$(echo "$ME" | tr - _)
set -- -c hot_standby_feedback=on -c max_slot_wal_keep_size=2GB -c wal_keep_size=128MB
if [ "$PRIMARY" != "$ME" ]; then
  printf '*:*:*:%s:%s\n' "$POSTGRES_USER" "$POSTGRES_PASSWORD" > /tmp/pgpass
  chown postgres /tmp/pgpass && chmod 600 /tmp/pgpass
  until [ -s /secrets/primary.env ]; do echo "flotila: waiting for the primary ($PRIMARY)"; sleep 5; done
  . /secrets/primary.env
  echo "$PRIMARY_HOST:$PRIMARY_PORT" > /tmp/flotila-primary
  P="host=$PRIMARY_HOST port=$PRIMARY_PORT user=$POSTGRES_USER passfile=/tmp/pgpass"
  slot() { psql "$P dbname=postgres" -qAtc "SELECT pg_create_physical_replication_slot('$SLOT') WHERE NOT EXISTS (SELECT 1 FROM pg_replication_slots WHERE slot_name = '$SLOT')" >/dev/null; }
  if [ ! -f "$PGDATA/standby.signal" ] || [ "$(cat "$PGDATA/flotila-replica" 2>/dev/null)" != "$PRIMARY $RESYNC" ]; then
    echo "flotila: copying the data from the primary ($PRIMARY at $PRIMARY_HOST:$PRIMARY_PORT)"
    until slot && find "$PGDATA" -mindepth 1 -delete && pg_basebackup -d "$P" -D "$PGDATA" -X stream -S "$SLOT" -c fast; do
      echo "flotila: copy failed; retrying in 10 s"; sleep 10
    done
    touch "$PGDATA/standby.signal"
    echo "$PRIMARY $RESYNC" > "$PGDATA/flotila-replica"
    chown -R postgres:postgres "$PGDATA" && chmod 700 "$PGDATA"
    echo "flotila: copy done; starting as a replica of $PRIMARY"
  else
    slot 2>/dev/null || echo "flotila: the primary is not reachable yet; starting as a replica anyway"
  fi
  set -- "$@" -c "primary_conninfo=$P application_name=$SLOT" -c "primary_slot_name=$SLOT"
fi
exec docker-entrypoint.sh postgres "$@"
