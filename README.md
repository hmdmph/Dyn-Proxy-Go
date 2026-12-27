# Dyn-Proxy-Go

[![License: MIT](https://img.shields.io/badge/License-MIT-yellow.svg)](https://opensource.org/licenses/MIT)
[![Go](https://img.shields.io/badge/Go-1.24+-00ADD8?logo=go&logoColor=white)](https://go.dev)

A small HTTP/HTTPS reverse proxy written in Go, with a dashboard. List your services in YAML, and each one gets a card on the dashboard and a path on the proxy.

## Features

- **Per-route targets** — Each path forwards to its own backend, with optional prefix stripping
- **Closed by default** — Only forwards to targets you configure
- **Dashboard UI** — One card per service, no JavaScript
- **Optional login** — HTTP basic auth for the dashboard and all routes
- **Host routing** — Optionally routes by `Host` header, for an explicit list of hosts
- **WebSockets and server-sent events** — Work without extra configuration
- **Structured logging** — One JSON line per request
- **Easy to run** — Single binary, distroless multi-arch image, Kubernetes manifests, `/health` endpoint

![dyn-proxy-go-UI](./dyn-proxy-go.png)

## Quick Start

### Docker

```bash
docker run --rm -p 8080:8080 \
  -v "$PWD/examples/proxies.yaml:/proxies.yaml:ro" \
  -e PROXY_LIST=/proxies.yaml \
  hmdmph/dyn-proxy-go:0.2
```

The same image is on GHCR as `ghcr.io/hmdmph/dyn-proxy-go`. The `0.2` tag follows patch releases; use a full version such as `0.2.0` to pin one.

Open http://localhost:8080 for the dashboard, or try `curl http://localhost:8080/httpbin/get`.

### Binary

Download one from the [releases page](https://github.com/hmdmph/Dyn-Proxy-Go/releases), or build it:

```bash
make build
./dyn-proxy-go -proxy-list=./examples/proxies.yaml
```

### Kubernetes

Edit `PROXY_LIST` in `k8s/configmap.yaml`, then:

```bash
make k8s-deploy
kubectl port-forward service/dyn-proxy-go-service 8080:80
```

To require a login, create the optional secret and restart the deployment:

```bash
kubectl create secret generic dyn-proxy-go-auth \
  --from-literal=BASIC_AUTH_USER=admin \
  --from-literal=BASIC_AUTH_PASSWORD='choose-a-password'
kubectl rollout restart deployment/dyn-proxy-go
```

## Configuration

### Proxy list

```yaml
proxyList:
  - name: Users API
    path: /users
    target: https://users.internal:8443
    stripPrefix: true
    icon: "👤"
```

| Field | Description |
|---|---|
| `name` | Text on the dashboard card |
| `path` | Path on the proxy. It matches whole segments, and the longest match wins |
| `target` | Backend URL, optionally with a base path. Without it, the card is only a link, and the default target handles the request |
| `stripPrefix` | Remove `path` before forwarding: `/users/42` reaches the backend as `/42` |
| `icon` | Emoji for the card. Random if empty |

With `stripPrefix`, redirects are corrected automatically, but links inside HTML pages are not. If an app uses absolute links such as `/static/app.js`, set its base URL to `path`; the proxy sends it in `X-Forwarded-Prefix`.

### Settings

Use flags or environment variables. Flags take precedence, and an invalid value stops the proxy at startup.

| Flag | Env variable | Default | Description |
|------|-------------|---------|-------------|
| `-proxy-list` | `PROXY_LIST` | | Proxy list: inline YAML, or a file path starting with `/` or `.` |
| `-port` | `LISTEN_PORT` | `8080` | Listen port |
| *(env only)* | `BASIC_AUTH_USER` | | Login user; set together with the password |
| *(env only)* | `BASIC_AUTH_PASSWORD` | | Login password |
| `-target-host` | `TARGET_HOST` | | Default target, for requests that match no route |
| `-target-port` | `TARGET_PORT` | `443` | Port for the default target and allowed hosts |
| `-target-scheme` | `TARGET_SCHEME` | `https` | Scheme for the default target and allowed hosts |
| `-sni` | `SNI` | target host | TLS server name for the default target |
| `-allowed-hosts` | `ALLOWED_HOSTS` | | Hosts that clients may select with the `Host` header |
| `-trust-forwarded-headers` | `TRUST_FORWARDED_HEADERS` | `false` | Keep incoming `X-Forwarded-*` headers |
| `-skip-tls-verify` | `SKIP_TLS_VERIFY` | `false` | Do not verify backend certificates |
| `-enable-tls` | `ENABLE_TLS` | `false` | Serve HTTPS |
| `-tls-cert` | `TLS_CERT_FILE` | `/etc/certs/tls.crt` | Certificate file |
| `-tls-key` | `TLS_KEY_FILE` | `/etc/certs/tls.key` | Private key file |
| `-read-timeout` | `READ_TIMEOUT` | `30` | Read timeout (seconds) |
| `-write-timeout` | `WRITE_TIMEOUT` | `30` | Write timeout (seconds). Raise it for large downloads |
| `-idle-timeout` | `IDLE_TIMEOUT` | `120` | Idle timeout (seconds) |
| `-log-level` | `LOG_LEVEL` | `info` | `debug`, `info`, `warn` or `error` |
| `-page-title` | `PAGE_TITLE` | | Dashboard title |
| `-sub-title` | `SUB_TITLE` | | Dashboard subtitle |
| `-page-gradient` | `PAGE_GRADIENT` | | Start color of the background gradient |
| `-page-title-icon` | `PAGE_TITLE_ICON` | | Icon before the title |

### How requests are routed

1. `/` is the dashboard and `/health` is the health check.
2. A proxy list entry with a `target` that matches the path.
3. A `Host` header listed in `ALLOWED_HOSTS`, forwarded to that host.
4. The default target, if `TARGET_HOST` is set.
5. Otherwise, 404.

### Routing by Host header

```bash
ALLOWED_HOSTS="httpbin.org,*.example.com" ./dyn-proxy-go
curl -H "Host: httpbin.org" http://localhost:8080/get
```

`*.example.com` covers subdomains only. `*` allows every host, which makes this an open proxy: only use it on a trusted network.

## Health Check

```bash
curl http://localhost:8080/health
```

```json
{"status":"healthy","timestamp":"2026-04-05T10:30:00Z"}
```

## Logging

One JSON line per request. Health checks are logged at `debug` level, and query strings are left out because they often carry tokens.

```json
{"time":"2026-12-27T10:30:01Z","level":"INFO","msg":"Request completed","method":"GET","path":"/httpbin/get","remote_addr":"172.17.0.1:51234","user_agent":"curl/8.7.1","request_host":"localhost:8080","status_code":200,"duration_ms":150}
```

## Project Structure

```
main.go              Entry point, graceful shutdown, health check command
config.go            Flags, environment variables, validation
models.go            Proxy list parsing
server.go            Server setup and route registration
handlers.go          Health, dashboard and default handlers
proxy.go             Forwarding, host rules, redirect rewriting
middleware.go        Logging, login, security headers
templates/           Dashboard HTML, embedded in the binary
examples/            Example proxy list
k8s/                 Kubernetes manifests
scripts/update.sh    Updates Go and modules, used by the scheduled workflow
```

To add behavior to every request, write a `middleware` and add it to the chain in `server.go`.

## Development

### Prerequisites

- Go 1.24+
- Podman (for the image commands)
- kubectl (for Kubernetes deployment)

### Make commands

```bash
make help            # Show all commands
make all             # Format, vet, test and build
make run-dev         # Run with the example proxy list
make release         # Build binaries for all platforms into dist/
make docker-build    # Build the multi-arch image
make docker-push     # Push it to Docker Hub
```

### Releasing

**Automatic:** every three weeks, the *Scheduled update* workflow updates Go and all modules, runs the tests, and publishes a patch release if anything changed. It reports the result in the "Automatic updates" issue. To run it at any time, use *Run workflow* on the Actions page.

**By hand:**

1. Update the version in `Makefile` and `k8s/deployment.yaml`, and add a section to `CHANGELOG.md`. For a new minor version, also update the image tags in `README.md` and `DOCKERHUB.md`.
2. Push a tag such as `0.3.0`.

Both publish the GitHub release with its binaries, and the images on Docker Hub and GHCR. Docker Hub needs a repository secret named `DOCKERHUB_TOKEN`, an access token with read and write access. If it expires, renew it and re-run the failed job.

## Security

- Use HTTPS when you enable the login. Basic auth is unencrypted over plain HTTP.
- With the login enabled, the `Authorization` header is used by the proxy and not forwarded, so backends cannot use it themselves.
- All routes share one origin in the browser, so backends can see each other's cookies. Only list backends you trust.
- The container is distroless and runs as non-root with a read-only filesystem and no capabilities.

## License

This project is licensed under the [MIT License](LICENSE).
