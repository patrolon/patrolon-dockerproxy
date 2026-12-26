# Usage

How to run the proxy. The repository holds no compose file; copy what you need
from here. To run it together with the Patrolon agent use the example in the
[agent's usage guide](https://github.com/patrolon/patrolon-agent-linux/blob/main/docs/USAGE.md).

## Find the socket's group

The proxy runs as user 65532 and needs the group that owns the Docker socket:

```sh
stat -c %g /var/run/docker.sock    # 0 with Docker Desktop
```

## Example service

The examples use the `latest` tag. No image exists before the first release,
`v0.0.1`; until then [build it yourself](#building-the-image).

```yaml
services:
  dockerproxy:
    image: ghcr.io/patrolon/patrolon-dockerproxy:latest
    restart: unless-stopped
    network_mode: none
    read_only: true
    cap_drop: [ALL]
    security_opt: ["no-new-privileges:true"]
    mem_limit: 128m
    pids_limit: 128
    group_add:
      - "${DOCKER_GID:-999}"
    environment:
      PROXY_LOG_LEVEL: ${PROXY_LOG_LEVEL:-info}
      PROXY_DENY_ALL: ${PROXY_DENY_ALL:-}
      PROXY_DISABLE_ENDPOINTS: ${PROXY_DISABLE_ENDPOINTS:-}
      PROXY_HIDE_CONTAINERS: ${PROXY_HIDE_CONTAINERS:-}
      PROXY_SHOW_CONTAINERS: ${PROXY_SHOW_CONTAINERS:-}
      PROXY_HIDE_LABELS: ${PROXY_HIDE_LABELS:-}
      PROXY_SHOW_LABELS: ${PROXY_SHOW_LABELS:-}
      PROXY_RATE_LIMIT: ${PROXY_RATE_LIMIT:-}
    volumes:
      - /var/run/docker.sock:/var/run/docker.sock
      - docker-proxy:/run/patrolon

volumes:
  docker-proxy:
```

A client mounts the `docker-proxy` volume, joins group `65532` and connects to
`/run/patrolon/docker.sock`.

## Restriction examples

| Goal | Setting |
|---|---|
| Hide the databases of Compose project `shop` | `PROXY_HIDE_CONTAINERS=shop-postgres-*,shop-redis-*` |
| Hide a Compose service in every project | `PROXY_HIDE_LABELS=com.docker.compose.service=postgres` |
| Show one compose project | `PROXY_SHOW_LABELS=com.docker.compose.project=shop` |
| Hide what is marked private | `PROXY_HIDE_LABELS=patrolon.private=true` |
| No events | `PROXY_DISABLE_ENDPOINTS=events` |
| Shut everything, now | `PROXY_DENY_ALL=true`, then recreate the container |

Names are matched in full: a Compose container is called
`<project>-<service>-<number>`, such as `shop-postgres-1`, and `*` is allowed
only at the end. To hide your own containers by label, add
`patrolon.private=true` to them:

```sh
docker run -d --label patrolon.private=true redis
```

All settings are listed in the [environment variables page](https://patrolon.dev/docs/en/install/env.html#docker-proxy).

## Building the image

```sh
docker build -t ghcr.io/patrolon/patrolon-dockerproxy:latest .
```
