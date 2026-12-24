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
(checked to parse to the same document), except in `invidious.yml` and
`zammad.yml`, which are verbatim. Files were fetched on 2026-12-24 at the
commit shown.

| File | Source | Commit | Commit date | Licence |
| --- | --- | --- | --- | --- |
| `immich.yml` | [immich-app/immich/docker/docker-compose.yml](https://github.com/immich-app/immich/blob/85f70ad871b60e01142c2cb24b626e4c8292b557/docker/docker-compose.yml) | `85f70ad871b6` | 2026-12-24 | AGPL-3.0 |
| `paperless.yml` | [paperless-ngx/paperless-ngx/docker/compose/docker-compose.postgres.yml](https://github.com/paperless-ngx/paperless-ngx/blob/a33bc003d95627658f93caadfa79ba2477307bf1/docker/compose/docker-compose.postgres.yml) | `a33bc003d956` | 2026-12-24 | GPL-3.0 |
| `plausible.yml` | [plausible/community-edition/compose.yml](https://github.com/plausible/community-edition/blob/5ce37d85f75fba08f2aeef016310f9f7abab5804/compose.yml) | `5ce37d85f75f` | 2026-11-23 | MIT |
| `umami.yml` | [umami-software/umami/docker-compose.yml](https://github.com/umami-software/umami/blob/71b7be542490e6b7b342e4cf6873af592fbc1833/docker-compose.yml) | `71b7be542490` | 2026-12-03 | MIT |
| `n8n.yml` | [n8n-io/n8n-hosting/docker-compose/withPostgres/docker-compose.yml](https://github.com/n8n-io/n8n-hosting/blob/417595accea71ceab17a89fe7e329b1b724ad94c/docker-compose/withPostgres/docker-compose.yml) | `417595accea7` | 2026-12-09 | MIT |
| `mattermost.yml` | [mattermost/docker/docker-compose.yml](https://github.com/mattermost/docker/blob/7ead5a1af03ee3641302386b85faf2c8580b4296/docker-compose.yml) | `7ead5a1af03e` | 2026-12-10 | Apache-2.0 |
| `authentik.yml` | [goauthentik/authentik/lifecycle/container/compose.yml](https://github.com/goauthentik/authentik/blob/11bb07285b39cf655dcb7cc6da6e56c9522423f8/lifecycle/container/compose.yml) | `11bb07285b39` | 2026-12-24 | MIT (outside website/ and enterprise/) |
| `supabase.yml` | [supabase/supabase/docker/docker-compose.yml](https://github.com/supabase/supabase/blob/b904e1ac8160403bb4b184ef1a6a12a15c75c79a/docker/docker-compose.yml) | `b904e1ac8160` | 2026-12-24 | Apache-2.0 |
| `penpot.yml` | [penpot/penpot/docker/images/docker-compose.yaml](https://github.com/penpot/penpot/blob/9546b1947221fbc2259ad275fce96cda15b48a51/docker/images/docker-compose.yaml) | `9546b1947221` | 2026-12-24 | MPL-2.0 |
| `mastodon.yml` | [mastodon/mastodon/docker-compose.yml](https://github.com/mastodon/mastodon/blob/aa681189f3ef03f319cdb8674c3bdb623f6da4f1/docker-compose.yml) | `aa681189f3ef` | 2026-12-23 | AGPL-3.0 |
| `listmonk.yml` | [knadh/listmonk/docker-compose.yml](https://github.com/knadh/listmonk/blob/41ada938d582373bf9234847a8d04cfea19bfb36/docker-compose.yml) | `41ada938d582` | 2026-12-24 | AGPL-3.0 |
| `uptime-kuma.yml` | [louislam/uptime-kuma/compose.yaml](https://github.com/louislam/uptime-kuma/blob/90ad84f78c9f4ae9a00b0dc38cc90496694e6b73/compose.yaml) | `90ad84f78c9f` | 2026-12-24 | MIT |
| `docmost.yml` | [docmost/docmost/docker-compose.yml](https://github.com/docmost/docmost/blob/b2157aeb82430f4ebc21abcef5cf147b97b945d0/docker-compose.yml) | `b2157aeb8243` | 2026-12-24 | AGPL-3.0 |
| `hoppscotch.yml` | [hoppscotch/hoppscotch/docker-compose.yml](https://github.com/hoppscotch/hoppscotch/blob/f690151d3f262c97305f87ddf141c6c39699b21e/docker-compose.yml) | `f690151d3f26` | 2026-11-27 | MIT |
| `twenty.yml` | [twentyhq/twenty/packages/twenty-docker/docker-compose.yml](https://github.com/twentyhq/twenty/blob/0ae76f6b08e07a60fa1436908a6bef3af06a4817/packages/twenty-docker/docker-compose.yml) | `0ae76f6b08e0` | 2026-12-24 | AGPL-3.0 |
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
| `minio.yml` | [minio/minio/docs/orchestration/docker-compose/docker-compose.yaml](https://github.com/minio/minio/blob/7aac2a2c5b7c882e68c1ce017d8256be2feea27f/docs/orchestration/docker-compose/docker-compose.yaml) | `7aac2a2c5b7c` | 2026-02-12 | AGPL-3.0 |
| `redash.yml` | [getredash/redash/compose.yaml](https://github.com/getredash/redash/blob/4b6a2fad4c304960cc3a3c97d38184a86f6335fc/compose.yaml) | `4b6a2fad4c30` | 2026-12-01 | BSD-2-Clause |
| `kong.yml` | [Kong/docker-kong/compose/docker-compose.yml](https://github.com/Kong/docker-kong/blob/79c4f5b728bb04f102984b9568b051301f7f04dd/compose/docker-compose.yml) | `79c4f5b728bb` | 2026-11-20 | Apache-2.0 |
| `langfuse.yml` | [langfuse/langfuse/docker-compose.yml](https://github.com/langfuse/langfuse/blob/55f7e1053b71db24a712d01f58a1ace1cd9585d0/docker-compose.yml) | `55f7e1053b71` | 2026-12-24 | MIT (outside ee/) |
| `firefly.yml` | [firefly-iii/docker/docker-compose.yml](https://github.com/firefly-iii/docker/blob/30265ce2c6035cdb0c63d37d42ada131d8e01d28/docker-compose.yml) | `30265ce2c603` | 2026-12-23 | AGPL-3.0 |
| `mealie.yml` | [mealie-recipes/mealie/docker/docker-compose.yml](https://github.com/mealie-recipes/mealie/blob/d179119fc599a5f6fdd2f7b4d0184f179f4404cc/docker/docker-compose.yml) | `d179119fc599` | 2026-12-24 | AGPL-3.0 |
| `linkwarden.yml` | [linkwarden/linkwarden/docker-compose.yml](https://github.com/linkwarden/linkwarden/blob/30a73ead9b24553133943d4c394d2480753932d5/docker-compose.yml) | `30a73ead9b24` | 2026-12-23 | AGPL-3.0 |
| `chatwoot.yml` | [chatwoot/chatwoot/docker-compose.production.yaml](https://github.com/chatwoot/chatwoot/blob/08c1f4657840b9f72a8e2ddc1f5553b190f40ce0/docker-compose.production.yaml) | `08c1f4657840` | 2026-12-24 | MIT (outside enterprise/) |
| `activepieces.yml` | [activepieces/activepieces/docker-compose.yml](https://github.com/activepieces/activepieces/blob/bc534072119205be7a4a61a66070d3e4855515d2/docker-compose.yml) | `bc5340721192` | 2026-12-24 | MIT (outside ee/) |
| `invidious.yml` | [iv-org/invidious/docker-compose.yml](https://github.com/iv-org/invidious/blob/1ee5530ccedf75aa52080643df472249d0807105/docker-compose.yml) | `1ee5530ccedf` | 2026-12-14 | AGPL-3.0 |
| `temporal.yml` | [temporalio/docker-compose/docker-compose-postgres.yml](https://github.com/temporalio/docker-compose/blob/cd6d3b19a3307e2cbbc4c1830228166e92caef24/docker-compose-postgres.yml) | `cd6d3b19a330` | 2026-01-05 | MIT |
| `rocketchat.yml` | [RocketChat/rocketchat-compose/compose.yml](https://github.com/RocketChat/rocketchat-compose/blob/967a4d3a8a7dd8be1836067f447a60cb10f86b00/compose.yml) | `967a4d3a8a7d` | 2026-07-30 | MIT |
| `zammad.yml` | [zammad/zammad-docker-compose/docker-compose.yml](https://github.com/zammad/zammad-docker-compose/blob/d7d6bab2c47b97e5dfc415a68f5d4f3eb318e583/docker-compose.yml) | `d7d6bab2c47b` | 2026-12-22 | AGPL-3.0 |
| `baserow.yml` | [baserow/baserow/docker-compose.yml](https://github.com/baserow/baserow/blob/1c5d857c367a880bfefa004b84a700bbddfd4763/docker-compose.yml) | `1c5d857c367a` | 2026-12-24 | MIT (outside premium/, enterprise/, docs/) |
| `ghost.yml` | [docker-library/docs/ghost/compose.yaml](https://github.com/docker-library/docs/blob/f085af1ceaf8712f28d12f27ed805f24c45361cf/ghost/compose.yaml) | `f085af1ceaf8` | 2026-12-24 | MIT |

## docker run commands

Copied from the README as shown there; in the docker-library docs the
`%%IMAGE%%` placeholder is replaced by the image's name.

| File | Source | Commit | Commit date | Licence |
| --- | --- | --- | --- | --- |
| `uptime-kuma.sh` | [louislam/uptime-kuma/README.md](https://github.com/louislam/uptime-kuma/blob/90ad84f78c9f4ae9a00b0dc38cc90496694e6b73/README.md) | `90ad84f78c9f` | 2026-12-24 | MIT |
| `vaultwarden.sh` | [dani-garcia/vaultwarden/README.md](https://github.com/dani-garcia/vaultwarden/blob/7a10c27a9591567906f90071b7bf0f6370a3a64f/README.md) | `7a10c27a9591` | 2026-12-24 | AGPL-3.0 |
| `jellyfin.sh` | [linuxserver/docker-jellyfin/README.md](https://github.com/linuxserver/docker-jellyfin/blob/9cddfb8cfb1f3fee562f53138eee87a15e4f07fa/README.md) | `9cddfb8cfb1f` | 2026-12-22 | GPL-3.0 |
| `homepage.sh` | [gethomepage/homepage/README.md](https://github.com/gethomepage/homepage/blob/f51602e1ceaf12cd213918c6ac309a25ab2a018a/README.md) | `f51602e1ceaf` | 2026-12-24 | GPL-3.0 |
| `ghost.sh` | [docker-library/docs/ghost/content.md](https://github.com/docker-library/docs/blob/f085af1ceaf8712f28d12f27ed805f24c45361cf/ghost/content.md) | `f085af1ceaf8` | 2026-12-24 | MIT |
| `nextcloud.sh` | [docker-library/docs/nextcloud/content.md](https://github.com/docker-library/docs/blob/f085af1ceaf8712f28d12f27ed805f24c45361cf/nextcloud/content.md) | `f085af1ceaf8` | 2026-12-24 | MIT |
