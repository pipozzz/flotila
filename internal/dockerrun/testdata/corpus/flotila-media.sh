docker run --detach \
  --name=media \
  --env PUID=1000 \
  -e PGID=1000 \
  -e TZ=Etc/UTC \
  --env PUBLIC_URL="https://media.example.com" `#optional` \
  --publish 127.0.0.1:8096:8096 \
  -p 8920:8920 `#optional` \
  -p 7359:7359/udp `#optional` \
  -p 1900:1900/udp `#optional` \
  --volume /srv/media/config/:/config/ \
  -v /srv/media/tv:/data/tvshows \
  -v /srv/media/movies:/data/movies:ro \
  --restart unless-stopped \
  ghcr.io/example/media-server:10.10.7
