# Changelog

## 0.2.0

This release closes an open-proxy hole and lets every dashboard card have its own backend. It contains **breaking changes**; see "Upgrading" below.

### Security

- **No longer an open proxy.** Before, any client could reach any host by sending it in the `Host` header, including internal ones. Now the proxy only forwards to targets you configure. Upgrading is strongly recommended.
- Optional login with `BASIC_AUTH_USER` and `BASIC_AUTH_PASSWORD`. The password is never passed on to backends.
- `X-Forwarded-*` headers sent by clients are dropped, unless `TRUST_FORWARDED_HEADERS=true`.
- The dashboard sends a strict Content Security Policy and no longer uses JavaScript.
- Logs no longer contain query strings, which often carry tokens.
- Updated to Go 1.27 and a Debian 13 distroless base image.

### Added

- `target`, `stripPrefix` and `icon` for each proxy list entry, so one proxy can serve many backends on any domain.
- `ALLOWED_HOSTS` for routing by `Host` header, with exact names and `*.example.com`.
- A `-healthcheck` flag, which the Docker image uses for its health check.
- Binaries for Linux, macOS and Windows, with checksums.

### Fixed

- Backend connections are reused. Before, every request opened a new one.
- WebSockets work. Before, they failed with a 502.
- Server-sent events arrive immediately and are not cut off by the server timeouts.
- Redirects stay on the proxy when it runs behind another domain or port.
- The `SNI` setting now takes effect.
- The Docker health check, `make kind-setup` and `make docker-run-dev` work.

### Upgrading

- **If you route by `Host` header**, list the hosts in `ALLOWED_HOSTS`, for example `ALLOWED_HOSTS=httpbin.org,*.example.com`. `ALLOWED_HOSTS=*` restores the old behavior, which is only safe on a trusted network.
- **`TARGET_HOST` has no default** (it was `example.com`). It now handles every request that matches no route or allowed host.
- **If the proxy runs behind an ingress or load balancer**, set `TRUST_FORWARDED_HEADERS=true` to keep the real client address and scheme.
- **Invalid settings stop the proxy at startup** instead of being ignored. This includes mistyped values, unknown proxy list fields and missing files.
- **Log messages changed.** Each request is now one `Request completed` line with `path` instead of `url`.
