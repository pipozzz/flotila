# Runs in a member of a MySQL or MariaDB database with replicas when
# role.env or primary.env changes (the server task's change script) and
# once the server is up (my_ha_start.sh, FLOTILA_START=1). The member named
# PRIMARY applies what it received from the old primary and turns
# writable; a replica copies the databases if it started empty, then
# replicates from the primary in primary.env (GTID auto-positioning, so it
# can follow a new primary that has the same history); a member that is no
# longer the primary restarts, and starts empty to copy the data again.
# shellcheck disable=SC1091,SC2153 # role.env and primary.env are rendered by Nomad
[ -n "$FLOTILA_START" ] || [ ! -f /tmp/flotila-copying ] || { echo "flotila: copying the data; the role is set when the copy ends"; exit 0; }
. /secrets/role.env
ME=$NOMAD_GROUP_NAME
PRIMARY=${PRIMARY:-db}
DATA=/var/lib/mysql
CNF=/tmp/flotila-my.cnf
q() { "$FLOTILA_CLIENT" --defaults-extra-file=$CNF -NBe "$1"; }
status() { "$FLOTILA_CLIENT" --defaults-extra-file=$CNF -e 'SHOW REPLICA STATUS\G'; }
io_running() { status | grep -Eq '(Replica|Slave)_IO_Running: Yes'; }
restart() {
  echo "flotila: $1"
  [ -n "$FLOTILA_START" ] || kill -TERM 1
  exit 0
}
q 'SELECT 1' >/dev/null 2>&1 || { echo "flotila: the server is not up yet"; exit 0; }
until mkdir /tmp/flotila-role.lock 2>/dev/null; do sleep 1; done
trap 'rmdir /tmp/flotila-role.lock' EXIT
# The replication login: root's password is longer than the 32 characters
# a replica's source password may have. Each member makes it itself, out
# of the binary log (it is not in the copy either), while it is writable.
repl_user() {
  rpw=$(printf %.32s "$(sed -n 's/^password="\(.*\)"$/\1/p' $CNF)")
  q "SET SESSION sql_log_bin = 0; CREATE USER IF NOT EXISTS 'flotila_repl'@'%' IDENTIFIED BY '$rpw'; ALTER USER 'flotila_repl'@'%' IDENTIFIED BY '$rpw'; GRANT REPLICATION SLAVE ON *.* TO 'flotila_repl'@'%'"
}
read_only() {
  if [ "$1" = ON ]; then
    q 'SET GLOBAL read_only = ON'
    [ "$FLOTILA_MY" != mysql ] || q 'SET GLOBAL super_read_only = ON'
  else
    [ "$FLOTILA_MY" != mysql ] || q 'SET GLOBAL super_read_only = OFF'
    q 'SET GLOBAL read_only = OFF'
  fi
}

if [ "$PRIMARY" = "$ME" ]; then
  if [ -n "$(status)" ]; then
    echo "flotila: $ME becomes the primary"
    # The old primary sends its last transactions while it shuts down:
    # wait for the stream to end (at most a minute), then for the applier
    # to finish what arrived (at most two).
    i=0; while io_running && [ $i -lt 30 ]; do sleep 2; i=$((i+1)); done
    q 'STOP REPLICA IO_THREAD'
    q 'START REPLICA SQL_THREAD'
    i=0; until status | grep -q 'read all relay log' || [ $i -ge 60 ]; do sleep 2; i=$((i+1)); done
    q 'STOP REPLICA'
    q 'RESET REPLICA ALL'
  fi
  # Its data is its own now: should it become a replica again, it copies.
  rm -f "$DATA/flotila-replica" /tmp/flotila-primary
  if [ "$(q 'SELECT @@global.read_only')" != 0 ]; then
    read_only OFF
    echo "flotila: $ME is the primary"
  fi
  repl_user
  exit 0
fi

# The primary's address and the root login (one password per database).
primary() {
  PRIMARY_HOST=
  [ -s /secrets/primary.env ] && . /secrets/primary.env
  pw=$(sed -n 's/^password="\(.*\)"$/\1/p' $CNF)
  printf '[client]\nuser=root\npassword="%s"\nhost=%s\nport=%s\n' "$pw" "$PRIMARY_HOST" "$PRIMARY_PORT" > /tmp/flotila-src.cnf
}
rq() { "$FLOTILA_CLIENT" --defaults-extra-file=/tmp/flotila-src.cnf -rNBe "$1"; }

# accounts prints the primary's users that the image's setup does not make
# (the apps' own, the ones made by hand) with their password hashes and
# rights. The copy leaves the mysql schema out; without them an app with a
# user of its own could not sign in after a promote, and the next change of
# such a user would stop the replication.
accounts() {
  more='' hex=''
  if [ "$FLOTILA_MY" = mysql ]; then hex='SET print_identified_with_as_hex = ON;'; else more="AND is_role = 'N'"; fi
  users=$(rq "SELECT CONCAT(QUOTE(user), '@', QUOTE(host)) FROM mysql.user WHERE user NOT IN ('', 'root', 'app', 'flotila_repl', 'healthcheck', 'mariadb.sys') AND user NOT LIKE 'mysql.%' $more") || return 1
  [ -n "$users" ] || return 0
  while IFS= read -r u; do
    c=$(rq "$hex SHOW CREATE USER $u" < /dev/null) && g=$(rq "SHOW GRANTS FOR $u" < /dev/null) || return 1
    printf '%s\n%s\n' "$c" "$g" | sed 's/^CREATE USER /CREATE USER IF NOT EXISTS /; s/$/;/'
  done << EOF
$users
EOF
}

# copy loads the primary's databases (all but the system ones) and the
# GTID position they are at. The dump goes to the volume first (it has
# the room, and a failed dump is not half loaded).
copy() {
  . /secrets/role.env
  PRIMARY=${PRIMARY:-db}
  primary
  [ -n "$PRIMARY_HOST" ] || { echo "flotila: waiting for the primary ($PRIMARY)"; return 1; }
  # It must be the primary (writable), not a member that was one.
  [ "$(rq 'SELECT @@global.read_only')" = 0 ] || return 1
  dbs=$(rq "SELECT GROUP_CONCAT(schema_name SEPARATOR ' ') FROM information_schema.schemata WHERE schema_name NOT IN ('mysql', 'sys', 'information_schema', 'performance_schema')")
  echo "flotila: copying $dbs from the primary ($PRIMARY at $PRIMARY_HOST:$PRIMARY_PORT)"
  q 'STOP REPLICA' 2>/dev/null; q 'RESET REPLICA ALL'
  # Before the dump: a user made after it comes with the replication.
  (umask 077; accounts > "$DATA/flotila-users.sql") || return 1
  # shellcheck disable=SC2086 # the database names are words
  if [ "$FLOTILA_MY" = mysql ]; then
    q 'RESET BINARY LOGS AND GTIDS' 2>/dev/null || q 'RESET MASTER' || return 1
    "$FLOTILA_DUMP" --defaults-extra-file=/tmp/flotila-src.cnf --single-transaction --set-gtid-purged=ON --triggers --routines --events --databases $dbs > "$DATA/flotila-copy.sql"
  else
    q 'RESET MASTER' || return 1
    # The GTID position comes as a comment; it becomes the replica's.
    "$FLOTILA_DUMP" --defaults-extra-file=/tmp/flotila-src.cnf --single-transaction --master-data=2 --gtid --triggers --routines --events --databases $dbs |
      sed 's/^-- SET GLOBAL gtid_slave_pos/SET GLOBAL gtid_slave_pos/' > "$DATA/flotila-copy.sql"
  fi || return 1
  # Not into this member's binary log: its GTIDs are the primary's.
  { echo 'SET SESSION sql_log_bin = 0;'; cat "$DATA/flotila-copy.sql"; } | "$FLOTILA_CLIENT" --defaults-extra-file=$CNF || return 1
  # -f: one right that cannot be granted here must not cost the others.
  { echo 'SET SESSION sql_log_bin = 0;'; cat "$DATA/flotila-users.sql"; } | "$FLOTILA_CLIENT" --defaults-extra-file=$CNF -f
  rm -f "$DATA/flotila-copy.sql" "$DATA/flotila-users.sql"
  repl_user || return 1
  echo "$PRIMARY $RESYNC" > "$DATA/flotila-replica"
  echo "flotila: copy done"
}

if [ -f /tmp/flotila-copying ]; then
  until copy; do echo "flotila: copy failed; retrying in 10 s"; sleep 10; done
  rm -f /tmp/flotila-copying
  rmdir /tmp/flotila-role.lock; trap - EXIT
  # Again with the role it has now (it may have changed meanwhile).
  exec sh /local/role.sh
fi
[ "$(cat "$DATA/flotila-replica" 2>/dev/null)" = "$PRIMARY $RESYNC" ] || restart "copying the data again (resync, or a replica of another primary)"
[ "$(q 'SELECT @@global.read_only')" = 1 ] || read_only ON
primary
[ -n "$PRIMARY_HOST" ] || { echo "flotila: no primary in Consul; waiting for one"; exit 0; }
[ "$PRIMARY_HOST:$PRIMARY_PORT" != "$(cat /tmp/flotila-primary 2>/dev/null)" ] || exit 0
echo "flotila: replicating from $PRIMARY at $PRIMARY_HOST:$PRIMARY_PORT"
rpw=$(printf %.32s "$pw")
q 'STOP REPLICA' 2>/dev/null
if [ "$FLOTILA_MY" = mysql ]; then
  q "CHANGE REPLICATION SOURCE TO SOURCE_HOST = '$PRIMARY_HOST', SOURCE_PORT = $PRIMARY_PORT, SOURCE_USER = 'flotila_repl', SOURCE_PASSWORD = '$rpw', SOURCE_AUTO_POSITION = 1, SOURCE_SSL = 1, GET_SOURCE_PUBLIC_KEY = 1, SOURCE_CONNECT_RETRY = 5"
else
  q "CHANGE MASTER TO MASTER_HOST = '$PRIMARY_HOST', MASTER_PORT = $PRIMARY_PORT, MASTER_USER = 'flotila_repl', MASTER_PASSWORD = '$rpw', MASTER_USE_GTID = slave_pos, MASTER_CONNECT_RETRY = 5"
fi && q 'START REPLICA' && echo "$PRIMARY_HOST:$PRIMARY_PORT" > /tmp/flotila-primary
exit 0
