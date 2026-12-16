# Sets up a one-node Garage on every start (idempotent): the layout, the
# access key and the bucket. Runs next to Garage (its network namespace).
set -e
A="http://127.0.0.1:3903/v2"
api() { curl -fsS -H "Authorization: Bearer $ADMIN_TOKEN" -H 'Content-Type: application/json' "$@"; }
i=0; until api "$A/GetClusterStatus" >/tmp/st 2>/dev/null; do i=$((i+1)); [ $i -lt 60 ] || { echo "garage not ready"; exit 1; }; sleep 2; done
node=$(grep -o '"id": *"[0-9a-f]\{64\}"' /tmp/st | head -1 | grep -o '[0-9a-f]\{64\}')
if ! grep -q '"role": *{' /tmp/st; then
  api -X POST "$A/UpdateClusterLayout" -d "{\"roles\":[{\"id\":\"$node\",\"zone\":\"dc1\",\"capacity\":1000000000000,\"tags\":[]}]}" >/dev/null
  v=$(api "$A/GetClusterLayout" | grep -o '"version": *[0-9]*' | head -1 | grep -o '[0-9]*$')
  api -X POST "$A/ApplyClusterLayout" -d "{\"version\":$((v+1))}" >/dev/null
  echo "flotila: layout applied"
fi
if ! api "$A/GetKeyInfo?id=$KEY_ID" >/dev/null 2>&1; then
  api -X POST "$A/ImportKey" -d "{\"accessKeyId\":\"$KEY_ID\",\"secretAccessKey\":\"$SECRET\",\"name\":\"app\"}" >/dev/null
  echo "flotila: key imported"
fi
if ! api "$A/GetBucketInfo?globalAlias=$BUCKET" >/tmp/b 2>/dev/null; then
  api -X POST "$A/CreateBucket" -d "{\"globalAlias\":\"$BUCKET\"}" >/tmp/b
  echo "flotila: bucket $BUCKET created"
fi
bid=$(grep -o '"id": *"[0-9a-f]\{64\}"' /tmp/b | head -1 | grep -o '[0-9a-f]\{64\}')
api -X POST "$A/AllowBucketKey" -d "{\"bucketId\":\"$bid\",\"accessKeyId\":\"$KEY_ID\",\"permissions\":{\"read\":true,\"write\":true,\"owner\":true}}" >/dev/null
echo "flotila: bucket $BUCKET ready"
