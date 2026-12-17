# Runs in a member of a postgres database with replicas when role.env or
# primary.env changes (the postgres task's change script) and once from the
# setup task (FLOTILA_SETUP=1). The member named PRIMARY promotes itself
# after the old primary's last WAL arrived; any other member that is not a
# replica of that primary restarts, and its start script copies the data.
# shellcheck disable=SC1091,SC2153 # role.env and primary.env are rendered by Nomad
. /secrets/role.env
ME=$NOMAD_GROUP_NAME
PRIMARY=${PRIMARY:-db}
export PGHOST=127.0.0.1 PGPORT=5432 PGUSER="$POSTGRES_USER" PGDATABASE=postgres PGPASSWORD="$POSTGRES_PASSWORD"
q() { psql -qAtc "$1"; }
restart() {
  echo "flotila: $1"
  # The postgres task's main process: a fast shutdown, then Nomad starts
  # the task again.
  [ -n "$FLOTILA_SETUP" ] || kill -INT 1
  exit 0
}
rec=$(q 'SELECT pg_is_in_recovery()' 2>/dev/null) || { echo "flotila: postgres is not up yet"; exit 0; }
if [ "$PRIMARY" = "$ME" ]; then
  if [ "$rec" = t ]; then
    echo "flotila: $ME becomes the primary"
    # The old primary sends its last WAL while it shuts down: wait for the
    # stream to end (at most a minute), then for the replay to catch up.
    i=0; while [ "$(q "SELECT count(*) FROM pg_stat_wal_receiver WHERE status = 'streaming'")" != 0 ] && [ $i -lt 30 ]; do sleep 2; i=$((i+1)); done
    i=0; until [ "$(q 'SELECT pg_last_wal_receive_lsn() IS NULL OR pg_last_wal_replay_lsn() >= pg_last_wal_receive_lsn()')" = t ] || [ $i -ge 60 ]; do sleep 2; i=$((i+1)); done
    q 'SELECT pg_promote(true, 300)' >/dev/null
    echo "flotila: $ME is the primary"
  fi
  # Slots of members that no longer exist would hold WAL.
  q "SELECT pg_drop_replication_slot(slot_name) FROM pg_replication_slots WHERE slot_name LIKE 'flotila\_db%' AND NOT active AND slot_name NOT IN ($FLOTILA_SLOTS)" >/dev/null || true
  exit 0
fi
[ "$rec" = t ] || restart "$PRIMARY is the primary now; restarting as its replica"
[ -n "$FLOTILA_SETUP" ] && exit 0
[ "$(cat "$PGDATA/flotila-replica" 2>/dev/null)" = "$PRIMARY $RESYNC" ] || restart "copying the data again (resync, or a replica of another primary)"
[ -s /secrets/primary.env ] && . /secrets/primary.env
[ -z "$PRIMARY_HOST" ] || [ "$PRIMARY_HOST:$PRIMARY_PORT" = "$(cat /tmp/flotila-primary 2>/dev/null)" ] || restart "the primary moved to $PRIMARY_HOST:$PRIMARY_PORT; restarting to follow it"
exit 0
