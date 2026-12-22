#!/usr/bin/env bash
# Cluster autoscaling against fake Hetzner and DigitalOcean APIs
# (fakehcloud/): run after up.sh (NODES=1 is enough). A server or droplet
# the group creates is a bs-style container (Hetzner 10.88.0.101...,
# DigitalOcean 10.88.0.151...) that runs its user data, so the whole path is
# real: introduction token, bootstrap.sh --join as a client, drain, delete.
#   test/bootstrap/autoscale.sh     start the fakes, point flotila on bs1 at them
#   then add a cloud account (any token but "bad") and a group in it
#   (docs/guide/autoscaling.md), with
#   "bootstrap_args": "--src /root/flotila --image 127.0.0.1:5000/pipozzz/flotila:0.0.0-test --cpu-total-compute 4000"
#   Hetzner:      provider hetzner, location nbg1, network "1"
#   DigitalOcean: provider digitalocean, "digitalocean": {"sizes": ["s-2vcpu-4gb"],
#                 "region": "fra1", "vpc": "5a4e1b2c-0000-4000-8000-000000000001"}
set -euo pipefail
cd "$(dirname "$0")"
ROOT=$(cd ../.. && pwd)
arch=$(docker version -f '{{.Server.Arch}}')
(cd fakehcloud && CGO_ENABLED=0 GOOS=linux GOARCH=$arch go build -o "$ROOT/test/bootstrap/.state/fakehcloud" .)
docker rm -f flotila-bs-hcloud >/dev/null 2>&1 || true
docker run -d --name flotila-bs-hcloud --network flotila-bs --ip 10.88.0.5 \
  -v /var/run/docker.sock:/var/run/docker.sock -v "$ROOT/test/bootstrap/.state/fakehcloud:/fakehcloud:ro" \
  -e REPO="$ROOT" --entrypoint /fakehcloud docker:cli >/dev/null
echo "==> fake Hetzner API on http://10.88.0.5:8080/v1, DigitalOcean on /v2 (logs: docker logs -f flotila-bs-hcloud)"

nomad_on() {
  docker exec -i bs1 sh -c '. /etc/profile.d/flotila-nomad.sh; NOMAD_CLI_SHOW_HINTS=0 NOMAD_TOKEN=$(cat /etc/flotila/nomad-management.token) nomad "$@"' nomad "$@"
}
# bootstrap.sh fetches the script over https; here the checkout is mounted.
docker exec bs1 sh -c '. /etc/profile.d/flotila-nomad.sh; export NOMAD_TOKEN=$(cat /etc/flotila/nomad-management.token) NOMAD_CLI_SHOW_HINTS=0
  set -e
  nomad var get -out json flotila/cluster/join | jq "{Items: (.Items + {script: \"file:///root/flotila/deploy/bootstrap.sh\"})}" |
    nomad var put -force -in json flotila/cluster/join - >/dev/null'
# The control plane talks to the fakes: its job with two more env vars.
nomad_on job inspect -json flotila |
  jq '{Job: (.Job // . | .TaskGroups[0].Tasks[0].Env.FLOTILA_HETZNER_ENDPOINT = "http://10.88.0.5:8080/v1"
    | .TaskGroups[0].Tasks[0].Env.FLOTILA_TEST_DIGITALOCEAN_ENDPOINT = "http://10.88.0.5:8080/v2")}' |
  nomad_on operator api -X POST /v1/jobs >/dev/null
echo "==> flotila on bs1 uses the fakes (job updated)"
