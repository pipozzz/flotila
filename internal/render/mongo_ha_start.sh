# Start of a MongoDB replica set member (render/ha.go). The arguments are
# mongod's further options. The control plane makes the members a replica
# set (server/mongoha.go); MongoDB elects the primary by itself.
d=/data/db
# The members trust each other by a key: the password's hash, so every
# member has it.
umask 077
rm -f /tmp/flotila-key
printf %s "$MONGO_INITDB_ROOT_PASSWORD" | sha256sum | cut -d' ' -f1 >/tmp/flotila-key
chown mongodb /tmp/flotila-key
if [ -f $d/flotila-resync ]; then
	echo "flotila: copying the data again from the other members"
	find $d -mindepth 1 -delete
fi
# Only the first member creates the user; the others get everything from the
# primary, and data of their own would only be thrown away.
[ "$NOMAD_GROUP_NAME" = db ] || unset MONGO_INITDB_ROOT_USERNAME MONGO_INITDB_ROOT_PASSWORD MONGO_INITDB_DATABASE
exec docker-entrypoint.sh mongod --replSet flotila --keyFile /tmp/flotila-key --bind_ip_all --quiet "$@"
