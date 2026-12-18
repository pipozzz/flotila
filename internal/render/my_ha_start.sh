# Starts one member of a MySQL or MariaDB database with replicas (the
# server task's entrypoint; "$@" is the server and its options). role.env
# names the primary; every other member is a GTID replica of it. A member
# whose data is not a replica of that primary yet (a new member, a former
# primary, a resync) starts empty, and role.sh copies the databases from
# the primary before it starts replicating.
# shellcheck disable=SC1091,SC2153 # role.env is rendered by Nomad
. /secrets/role.env
ME=$NOMAD_GROUP_NAME
PRIMARY=${PRIMARY:-db}
DATA=/var/lib/mysql
# The root login for role.sh and the checks (TCP: only the real server
# listens there, not the one the image's entrypoint runs to set up).
printf '[client]\nuser=root\npassword="%s"\nhost=127.0.0.1\nport=3306\n' "${MYSQL_ROOT_PASSWORD:-$MARIADB_ROOT_PASSWORD}" > /tmp/flotila-my.cnf
chmod 600 /tmp/flotila-my.cnf
rm -f /tmp/flotila-copying /tmp/flotila-primary
if [ "$PRIMARY" != "$ME" ]; then
  if [ "$(cat "$DATA/flotila-replica" 2>/dev/null)" = "$PRIMARY $RESYNC" ]; then
    # A replica with its data: read-only from the start.
    set -- "$@" --read-only=ON
    [ "$FLOTILA_MY" = mysql ] && set -- "$@" --super-read-only=ON
  else
    echo "flotila: not a replica of $PRIMARY yet; starting empty to copy the data from it"
    find "$DATA" -mindepth 1 -delete
    touch /tmp/flotila-copying
  fi
fi
docker-entrypoint.sh "$@" &
pid=$!
# Nomad stops the task (and role.sh restarts it) with a signal to this
# shell: the server shuts down cleanly, then the task ends.
trap 'kill -TERM $pid 2>/dev/null' TERM INT
(
  until "$FLOTILA_CLIENT" --defaults-extra-file=/tmp/flotila-my.cnf -e 'SELECT 1' >/dev/null 2>&1; do
    kill -0 $pid 2>/dev/null || exit 0
    sleep 2
  done
  FLOTILA_START=1 sh /local/role.sh
) &
while :; do
  wait $pid
  code=$?
  kill -0 $pid 2>/dev/null || exit $code
done
