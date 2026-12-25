# Compose corpus

Real-world docker-compose files of popular self-hosted projects, as their
repositories publish them, for `TestCorpus` in `internal/compose`: each
file converts without an error, every app and database of the result
validates like its PUT, and the warnings and the flotila.yaml are compared
with `golden/<name>.yaml`. After a change to the converter:

```sh
go test ./internal/compose -run Corpus -update   # rewrite golden/
git diff internal/compose/testdata/corpus/golden # review what changed
```

The files are also seeds of `FuzzConvert`. Docker run commands that projects
document in their READMEs are a second corpus in
`internal/dockerrun/testdata/corpus` (`TestCorpus` there, the same
`-update` flag), listed at the end.

The files are test data only, never executed. Each keeps its project's
licence (below); the only change is that whole-line comments were removed
(checked to parse to the same document). Only projects under permissive
licences (MIT, Apache-2.0, BSD, MPL-2.0, CC0) are taken, never GPL or AGPL;
shapes that no such file shows are in files written for flotila
(`flotila-*`, Apache-2.0 like the repository). Files were fetched on
2026-12-24 or 2026-12-25 at the commit shown.

| File | Source | Commit | Commit date | Licence |
| --- | --- | --- | --- | --- |
| `plausible.yml` | [plausible/community-edition/compose.yml](https://github.com/plausible/community-edition/blob/5ce37d85f75fba08f2aeef016310f9f7abab5804/compose.yml) | `5ce37d85f75f` | 2026-11-23 | MIT |
| `umami.yml` | [umami-software/umami/docker-compose.yml](https://github.com/umami-software/umami/blob/71b7be542490e6b7b342e4cf6873af592fbc1833/docker-compose.yml) | `71b7be542490` | 2026-12-03 | MIT |
| `n8n.yml` | [n8n-io/n8n-hosting/docker-compose/withPostgres/docker-compose.yml](https://github.com/n8n-io/n8n-hosting/blob/417595accea71ceab17a89fe7e329b1b724ad94c/docker-compose/withPostgres/docker-compose.yml) | `417595accea7` | 2026-12-09 | MIT |
| `mattermost.yml` | [mattermost/docker/docker-compose.yml](https://github.com/mattermost/docker/blob/7ead5a1af03ee3641302386b85faf2c8580b4296/docker-compose.yml) | `7ead5a1af03e` | 2026-12-10 | Apache-2.0 |
| `authentik.yml` | [goauthentik/authentik/lifecycle/container/compose.yml](https://github.com/goauthentik/authentik/blob/11bb07285b39cf655dcb7cc6da6e56c9522423f8/lifecycle/container/compose.yml) | `11bb07285b39` | 2026-12-24 | MIT (outside website/ and enterprise/) |
| `supabase.yml` | [supabase/supabase/docker/docker-compose.yml](https://github.com/supabase/supabase/blob/b904e1ac8160403bb4b184ef1a6a12a15c75c79a/docker/docker-compose.yml) | `b904e1ac8160` | 2026-12-24 | Apache-2.0 |
| `penpot.yml` | [penpot/penpot/docker/images/docker-compose.yaml](https://github.com/penpot/penpot/blob/9546b1947221fbc2259ad275fce96cda15b48a51/docker/images/docker-compose.yaml) | `9546b1947221` | 2026-12-24 | MPL-2.0 |
| `uptime-kuma.yml` | [louislam/uptime-kuma/compose.yaml](https://github.com/louislam/uptime-kuma/blob/90ad84f78c9f4ae9a00b0dc38cc90496694e6b73/compose.yaml) | `90ad84f78c9f` | 2026-12-24 | MIT |
| `hoppscotch.yml` | [hoppscotch/hoppscotch/docker-compose.yml](https://github.com/hoppscotch/hoppscotch/blob/f690151d3f262c97305f87ddf141c6c39699b21e/docker-compose.yml) | `f690151d3f26` | 2026-11-27 | MIT |
| `calcom.yml` | [calcom/docker/docker-compose.yaml](https://github.com/calcom/docker/blob/4d6a0c425e958e9255c33d872c4975975fe4b074/docker-compose.yaml) | `4d6a0c425e95` | 2025-10-29 | MIT |
| `awesome-wordpress.yml` | [docker/awesome-compose/wordpress-mysql/compose.yaml](https://github.com/docker/awesome-compose/blob/2fee7d3e736cd8a6576bdbc8ac8b85508b5f5959/wordpress-mysql/compose.yaml) | `2fee7d3e736c` | 2026-11-30 | CC0-1.0 |
| `awesome-nextcloud.yml` | [docker/awesome-compose/nextcloud-redis-mariadb/compose.yaml](https://github.com/docker/awesome-compose/blob/2fee7d3e736cd8a6576bdbc8ac8b85508b5f5959/nextcloud-redis-mariadb/compose.yaml) | `2fee7d3e736c` | 2026-11-30 | CC0-1.0 |
| `awesome-gitea.yml` | [docker/awesome-compose/gitea-postgres/compose.yaml](https://github.com/docker/awesome-compose/blob/2fee7d3e736cd8a6576bdbc8ac8b85508b5f5959/gitea-postgres/compose.yaml) | `2fee7d3e736c` | 2026-11-30 | CC0-1.0 |
| `awesome-traefik.yml` | [docker/awesome-compose/traefik-golang/compose.yaml](https://github.com/docker/awesome-compose/blob/2fee7d3e736cd8a6576bdbc8ac8b85508b5f5959/traefik-golang/compose.yaml) | `2fee7d3e736c` | 2026-11-30 | CC0-1.0 |
| `awesome-portainer.yml` | [docker/awesome-compose/portainer/compose.yaml](https://github.com/docker/awesome-compose/blob/2fee7d3e736cd8a6576bdbc8ac8b85508b5f5959/portainer/compose.yaml) | `2fee7d3e736c` | 2026-11-30 | CC0-1.0 |
| `awesome-pihole.yml` | [docker/awesome-compose/pihole-cloudflared-DoH/compose.yaml](https://github.com/docker/awesome-compose/blob/2fee7d3e736cd8a6576bdbc8ac8b85508b5f5959/pihole-cloudflared-DoH/compose.yaml) | `2fee7d3e736c` | 2026-11-30 | CC0-1.0 |
| `awesome-elk.yml` | [docker/awesome-compose/elasticsearch-logstash-kibana/compose.yaml](https://github.com/docker/awesome-compose/blob/2fee7d3e736cd8a6576bdbc8ac8b85508b5f5959/elasticsearch-logstash-kibana/compose.yaml) | `2fee7d3e736c` | 2026-11-30 | CC0-1.0 |
| `awesome-prometheus.yml` | [docker/awesome-compose/prometheus-grafana/compose.yaml](https://github.com/docker/awesome-compose/blob/2fee7d3e736cd8a6576bdbc8ac8b85508b5f5959/prometheus-grafana/compose.yaml) | `2fee7d3e736c` | 2026-11-30 | CC0-1.0 |
| `awesome-plex.yml` | [docker/awesome-compose/plex/compose.yaml](https://github.com/docker/awesome-compose/blob/2fee7d3e736cd8a6576bdbc8ac8b85508b5f5959/plex/compose.yaml) | `2fee7d3e736c` | 2026-11-30 | CC0-1.0 |
| `redash.yml` | [getredash/redash/compose.yaml](https://github.com/getredash/redash/blob/4b6a2fad4c304960cc3a3c97d38184a86f6335fc/compose.yaml) | `4b6a2fad4c30` | 2026-12-01 | BSD-2-Clause |
| `kong.yml` | [Kong/docker-kong/compose/docker-compose.yml](https://github.com/Kong/docker-kong/blob/79c4f5b728bb04f102984b9568b051301f7f04dd/compose/docker-compose.yml) | `79c4f5b728bb` | 2026-11-20 | Apache-2.0 |
| `langfuse.yml` | [langfuse/langfuse/docker-compose.yml](https://github.com/langfuse/langfuse/blob/55f7e1053b71db24a712d01f58a1ace1cd9585d0/docker-compose.yml) | `55f7e1053b71` | 2026-12-24 | MIT (outside ee/) |
| `chatwoot.yml` | [chatwoot/chatwoot/docker-compose.production.yaml](https://github.com/chatwoot/chatwoot/blob/08c1f4657840b9f72a8e2ddc1f5553b190f40ce0/docker-compose.production.yaml) | `08c1f4657840` | 2026-12-24 | MIT (outside enterprise/) |
| `activepieces.yml` | [activepieces/activepieces/docker-compose.yml](https://github.com/activepieces/activepieces/blob/bc534072119205be7a4a61a66070d3e4855515d2/docker-compose.yml) | `bc5340721192` | 2026-12-24 | MIT (outside ee/) |
| `temporal.yml` | [temporalio/docker-compose/docker-compose-postgres.yml](https://github.com/temporalio/docker-compose/blob/cd6d3b19a3307e2cbbc4c1830228166e92caef24/docker-compose-postgres.yml) | `cd6d3b19a330` | 2026-01-05 | MIT |
| `rocketchat.yml` | [RocketChat/rocketchat-compose/compose.yml](https://github.com/RocketChat/rocketchat-compose/blob/967a4d3a8a7dd8be1836067f447a60cb10f86b00/compose.yml) | `967a4d3a8a7d` | 2026-07-30 | MIT |
| `baserow.yml` | [baserow/baserow/docker-compose.yml](https://github.com/baserow/baserow/blob/1c5d857c367a880bfefa004b84a700bbddfd4763/docker-compose.yml) | `1c5d857c367a` | 2026-12-24 | MIT (outside premium/, enterprise/, docs/) |
| `ghost.yml` | [docker-library/docs/ghost/compose.yaml](https://github.com/docker-library/docs/blob/f085af1ceaf8712f28d12f27ed805f24c45361cf/ghost/compose.yaml) | `f085af1ceaf8` | 2026-12-24 | MIT |
| `librechat.yml` | [danny-avila/LibreChat/docker-compose.yml](https://github.com/danny-avila/LibreChat/blob/8eea3e956297749ea8ced98abf8631dba174ede7/docker-compose.yml) | `8eea3e956297` | 2026-12-07 | MIT |
| `netbox.yml` | [netbox-community/netbox-docker/docker-compose.yml](https://github.com/netbox-community/netbox-docker/blob/dabae58872925d91c882cd037681588ca0ee1511/docker-compose.yml) | `dabae5887292` | 2026-11-13 | Apache-2.0 |
| `superset.yml` | [apache/superset/docker-compose-non-dev.yml](https://github.com/apache/superset/blob/2b7e4466c6d51facd5ca4e7097db6f1032a0ec94/docker-compose-non-dev.yml) | `2b7e4466c6d5` | 2026-12-07 | Apache-2.0 |
| `hasura.yml` | [hasura/graphql-engine/install-manifests/docker-compose/docker-compose.yaml](https://github.com/hasura/graphql-engine/blob/98ef5702966f88a9b6454597c7f0b623227b557d/install-manifests/docker-compose/docker-compose.yaml) | `98ef5702966f` | 2026-12-15 | Apache-2.0 |
| `taiga.yml` | [taigaio/taiga-docker/docker-compose.yml](https://github.com/taigaio/taiga-docker/blob/05fdc62ac6c4f6ddfd0b335824d6f7cb1760f391/docker-compose.yml) | `05fdc62ac6c4` | 2023-08-08 | MPL-2.0 |
| `voting.yml` | [dockersamples/example-voting-app/docker-compose.yml](https://github.com/dockersamples/example-voting-app/blob/620c76c7156822730658982406124741306e976f/docker-compose.yml) | `620c76c71568` | 2024-10-10 | Apache-2.0 |
| `pterodactyl.yml` | [pterodactyl/panel/docker-compose.example.yml](https://github.com/pterodactyl/panel/blob/6c0413e39bce315a3465bd7c86b552c0040eae53/docker-compose.example.yml) | `6c0413e39bce` | 2026-10-05 | MIT |
| `flotila-minio.yml` | written for flotila: a distributed MinIO behind nginx, hostnames, `stop_signal`, `init` | | | Apache-2.0 |
| `flotila-stack.yml` | written for flotila: a shared `x-` service block with a database role of its own, memcached, `configs` with `content`, `${VAR:+…}` arguments, `depends_on` `restart`, an internal network, Immich's VectorChord Postgres, host files, a multi-line env value, `build` with `image` | | | Apache-2.0 |

## docker run commands

Copied from the README as shown there, without a leading `$ ` prompt; in
the docker-library docs the `%%IMAGE%%` placeholder is replaced by the
image's name.

| File | Source | Commit | Commit date | Licence |
| --- | --- | --- | --- | --- |
| `uptime-kuma.sh` | [louislam/uptime-kuma/README.md](https://github.com/louislam/uptime-kuma/blob/90ad84f78c9f4ae9a00b0dc38cc90496694e6b73/README.md) | `90ad84f78c9f` | 2026-12-24 | MIT |
| `ghost.sh` | [docker-library/docs/ghost/content.md](https://github.com/docker-library/docs/blob/f085af1ceaf8712f28d12f27ed805f24c45361cf/ghost/content.md) | `f085af1ceaf8` | 2026-12-24 | MIT |
| `nextcloud.sh` | [docker-library/docs/nextcloud/content.md](https://github.com/docker-library/docs/blob/f085af1ceaf8712f28d12f27ed805f24c45361cf/nextcloud/content.md) | `f085af1ceaf8` | 2026-12-24 | MIT |
| `watchtower.sh` | [containrrr/watchtower/README.md](https://github.com/containrrr/watchtower/blob/ca0e86e824ec05389ab972ea97d04d4bf0476e90/README.md) | `ca0e86e824ec` | 2025-12-17 | Apache-2.0 |
| `syncthing.sh` | [syncthing/syncthing/README-Docker.md](https://github.com/syncthing/syncthing/blob/f8c44923c71747e48ea1625e4c9821fa6b274588/README-Docker.md) | `f8c44923c717` | 2025-09-29 | MPL-2.0 |
| `changedetection.sh` | [dgtlmoon/changedetection.io/README.md](https://github.com/dgtlmoon/changedetection.io/blob/91fe0f752c24e96ace00671ce960801772c26110/README.md) | `91fe0f752c24` | 2026-11-04 | Apache-2.0 |
| `traefik.sh` | [traefik/traefik/README.md](https://github.com/traefik/traefik/blob/5ce4f5aadb64f91e4249512265bb9e2c6881e079/README.md) | `5ce4f5aadb64` | 2026-12-21 | MIT |
| `flotila-media.sh` | written for flotila: long and `=` flags, `` `#optional` `` comments, UDP ports, a published address, bind mounts | | | Apache-2.0 |
