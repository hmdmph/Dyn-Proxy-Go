# Dyn-Proxy-Go

A small reverse proxy with a dashboard. List your services in YAML, and each one gets a card on the dashboard and a path on the proxy.

Source, full documentation and release notes: https://github.com/hmdmph/Dyn-Proxy-Go

**Tags:** `0.2` follows patch releases, `latest` is the newest version, and full versions such as `0.2.0` never change. All are for linux/amd64 and linux/arm64, and are also on GHCR as `ghcr.io/hmdmph/dyn-proxy-go`. Versions before 0.2.0 are open proxies: any client can use them to reach other hosts. Please upgrade.

## Quick start

Create `proxies.yaml`:

```yaml
proxyList:
  - name: HTTPBin
    path: /httpbin
    target: https://httpbin.org
    stripPrefix: true
    icon: "🧪"
```

Run it:

```bash
docker run --rm -p 8080:8080 \
  -v "$PWD/proxies.yaml:/proxies.yaml:ro" \
  -e PROXY_LIST=/proxies.yaml \
  hmdmph/dyn-proxy-go:0.2
```

Open http://localhost:8080 for the dashboard, or try `curl http://localhost:8080/httpbin/get`.

## Docker Compose

```yaml
services:
  proxy:
    image: hmdmph/dyn-proxy-go:0.2
    ports:
      - "8080:8080"
    environment:
      PAGE_TITLE: My services
      BASIC_AUTH_USER: admin
      BASIC_AUTH_PASSWORD: ${PROXY_PASSWORD:?set PROXY_PASSWORD}
      PROXY_LIST: |
        proxyList:
          - name: Users API
            path: /users
            target: http://users:3000
            stripPrefix: true
    read_only: true
    cap_drop: [ALL]
    restart: unless-stopped
```

## Common settings

| Variable | Default | Description |
|---|---|---|
| `PROXY_LIST` | | Proxy list, as YAML or as a file path |
| `BASIC_AUTH_USER`, `BASIC_AUTH_PASSWORD` | | Require a login (set both) |
| `TARGET_HOST` | | Backend for requests that match no route |
| `ALLOWED_HOSTS` | | Hosts that clients may select with the `Host` header |
| `TRUST_FORWARDED_HEADERS` | `false` | Set to `true` behind a trusted ingress or load balancer |
| `LISTEN_PORT` | `8080` | Port inside the container |
| `PAGE_TITLE`, `SUB_TITLE` | | Dashboard texts |
| `LOG_LEVEL` | `info` | `debug`, `info`, `warn` or `error` |

[All settings](https://github.com/hmdmph/Dyn-Proxy-Go#configuration)

The login travels unencrypted over plain HTTP. Use HTTPS (`ENABLE_TLS=true` with a certificate, or a TLS ingress) outside your own machine.

The image is distroless, runs as a non-root user, and has a built-in health check at `/health`.
