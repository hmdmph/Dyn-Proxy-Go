package main

import (
	"crypto/tls"
	"net"
	"net/http"
	"net/http/httputil"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

// newTransport creates the connection pool used to reach backends. It must be
// shared between requests: a transport per request never reuses connections.
func newTransport(skipTLSVerify bool) *http.Transport {
	return &http.Transport{
		DialContext: (&net.Dialer{
			Timeout:   30 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		// ServerName is left empty so that SNI follows each target's hostname.
		TLSClientConfig:       &tls.Config{InsecureSkipVerify: skipTLSVerify},
		MaxIdleConns:          100,
		MaxIdleConnsPerHost:   32,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
	}
}

// upstream describes where and how to forward a request.
type upstream struct {
	target       *url.URL
	prefix       string // Path prefix that was stripped from the request, if any
	preserveHost bool   // Send the client's Host header instead of the target's
	transport    http.RoundTripper
}

// proxyTo returns a handler that forwards requests to the upstream.
func (ps *ProxyServer) proxyTo(up upstream) http.Handler {
	proxy := &httputil.ReverseProxy{
		Transport: up.transport,
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(up.target)
			pr.Out.URL.RawQuery = pr.In.URL.RawQuery // Forward the query untouched
			if up.preserveHost {
				pr.Out.Host = pr.In.Host
			}
			ps.setForwardedHeaders(pr)
			if up.prefix != "" {
				pr.Out.Header.Set("X-Forwarded-Prefix", up.prefix)
			}
		},
		ModifyResponse: func(resp *http.Response) error {
			if location := resp.Header.Get("Location"); location != "" {
				resp.Header.Set("Location", rewriteLocation(location, up.target, up.prefix))
			}
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			ps.logger.Error("Proxy error occurred",
				"error", err.Error(),
				"method", r.Method,
				"path", r.URL.Path,
				"target_host", up.target.Host,
			)
			http.Error(w, "Bad Gateway", http.StatusBadGateway)
		},
	}

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// ServeMux resolves plain ".." segments, but not encoded ones (..%2f),
		// which could otherwise climb out of the target's base path.
		if slices.Contains(strings.Split(r.URL.Path, "/"), "..") {
			http.Error(w, "Bad Request", http.StatusBadRequest)
			return
		}
		proxy.ServeHTTP(w, r)
	})
}

// setForwardedHeaders tells the backend about the original request. Values sent
// by the client are dropped unless the proxy sits behind a trusted one.
func (ps *ProxyServer) setForwardedHeaders(pr *httputil.ProxyRequest) {
	if !ps.config.TrustForwardedHeaders {
		pr.SetXForwarded()
		pr.Out.Header.Del("X-Forwarded-Prefix")
		return
	}
	pr.Out.Header["X-Forwarded-For"] = pr.In.Header["X-Forwarded-For"]
	pr.SetXForwarded() // Appends the client address to X-Forwarded-For
	for _, name := range []string{"X-Forwarded-Host", "X-Forwarded-Proto"} {
		if value := pr.In.Header.Get(name); value != "" {
			pr.Out.Header.Set(name, value)
		}
	}
}

// hostTarget returns the backend selected by the Host header, or nil if the
// host is not in the allowed list.
func (ps *ProxyServer) hostTarget(host string) *url.URL {
	name := normalizeHostname((&url.URL{Host: host}).Hostname())
	if name == "" || !hostAllowed(ps.config.AllowedHosts, name) {
		return nil
	}
	return buildTarget(ps.config.TargetScheme, name, ps.config.TargetPort)
}

// hostAllowed matches a normalized hostname against exact names, "*.domain"
// (subdomains only) and "*". Loopback names must be listed exactly.
func hostAllowed(allowed []string, name string) bool {
	if slices.Contains(allowed, name) {
		return true
	}
	if isLoopback(name) {
		return false
	}
	return slices.ContainsFunc(allowed, func(pattern string) bool {
		return pattern == "*" ||
			(strings.HasPrefix(pattern, "*.") && strings.HasSuffix(name, pattern[1:]))
	})
}

func isLoopback(name string) bool {
	if name == "localhost" || strings.HasSuffix(name, ".localhost") {
		return true
	}
	addr, err := netip.ParseAddr(name)
	if err != nil {
		return false
	}
	addr = addr.Unmap() // ::ffff:127.0.0.1 is loopback too
	return addr.IsLoopback() || addr.IsUnspecified()
}

func normalizeHostname(name string) string {
	return strings.TrimSuffix(strings.ToLower(name), ".")
}

// buildTarget creates a target URL, leaving out the port when it is the
// scheme's default so that backends receive a clean Host header.
func buildTarget(scheme, host string, port int) *url.URL {
	target := &url.URL{Scheme: scheme, Host: net.JoinHostPort(host, strconv.Itoa(port))}
	if strconv.Itoa(port) == defaultPort(scheme) {
		target.Host = strings.TrimSuffix(target.Host, ":"+target.Port())
	}
	return target
}

func defaultPort(scheme string) string {
	if scheme == "https" {
		return "443"
	}
	return "80"
}

// rewriteLocation keeps redirects on the proxy. A redirect to the target
// becomes a path-only one, which is correct whatever scheme, host and port the
// browser used. Redirects to other hosts are returned unchanged.
func rewriteLocation(location string, target *url.URL, prefix string) string {
	u, err := url.Parse(location)
	if err != nil {
		return location
	}
	if u.Host != "" {
		if !sameHost(u, target) {
			return location
		}
	} else if u.Scheme != "" || !strings.HasPrefix(u.Path, "/") {
		return location // Relative to the current page
	}

	base := strings.TrimSuffix(target.EscapedPath(), "/")
	rest, ok := strings.CutPrefix(u.EscapedPath(), base)
	if !ok || (rest != "" && rest[0] != '/') {
		return location // Outside the part of the target that is proxied
	}

	// Exactly one leading slash: "//host" would send the browser elsewhere.
	rewritten := prefix + "/" + strings.TrimLeft(rest, "/")
	if u.RawQuery != "" {
		rewritten += "?" + u.RawQuery
	}
	if u.Fragment != "" {
		rewritten += "#" + u.EscapedFragment()
	}
	return rewritten
}

// sameHost reports whether a redirect points at the target, ignoring "www.".
func sameHost(location, target *url.URL) bool {
	name := func(u *url.URL) string {
		return strings.TrimPrefix(normalizeHostname(u.Hostname()), "www.")
	}
	if name(location) != name(target) {
		return false
	}
	targetPort := target.Port()
	if targetPort == "" {
		targetPort = defaultPort(target.Scheme)
	}
	return location.Port() == "" || location.Port() == targetPort
}
