# Asks the MongoDB server in this container for its role and prints
# role|answer: primary, secondary or other, and the answer to hello in
# base64 (server/mongoha.go reads the members from it). A plain connection:
# mongosh would take a second of CPU and 100 MB each time, and this runs
# every few seconds.
# shellcheck disable=SC3025,SC2016 # run by bash; $db is a field's name
exec 3<>/dev/tcp/127.0.0.1/27017 || exit 1
printf '\x34\0\0\0\1\0\0\0\0\0\0\0\xdd\7\0\0\0\0\0\0\0\x1f\0\0\0\x10hello\0\1\0\0\0\2$db\0\6\0\0\0admin\0\0' >&3
n=$(head -c4 <&3 | od -An -tu4) || exit 1
[ "$((n))" -gt 4 ] || exit 1
a=$(head -c $((n - 4)) <&3 | base64 -w0)
is() { printf %s "$a" | base64 -d | grep -aqP "$1\\x00\\x01"; }
role=other
if is isWritablePrimary; then role=primary; elif is secondary; then role=secondary; fi
echo "$role|$a"
