package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// startProxy runs the full handler chain with the given config.
func startProxy(t *testing.T, config *Config) *httptest.Server {
	t.Helper()
	config.LogLevel = slog.LevelError + 1 // Silent
	if config.TargetScheme == "" {
		config.TargetScheme = "http"
	}
	ps, err := NewProxyServer(config)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewUnstartedServer(ps.server.Handler)
	server.Config.ReadTimeout = config.ReadTimeout
	server.Config.WriteTimeout = config.WriteTimeout
	server.Start()
	t.Cleanup(server.Close)
	return server
}

func startBackend(t *testing.T, handler http.HandlerFunc) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	return server
}

func mustProxyList(t *testing.T, yaml string) *ProxyListConfig {
	t.Helper()
	list, err := parseProxyList(yaml)
	if err != nil {
		t.Fatal(err)
	}
	return list
}

func route(t *testing.T, path, target string, strip bool) *ProxyListConfig {
	t.Helper()
	return mustProxyList(t, fmt.Sprintf("proxyList: [{name: Test, path: %s, target: '%s', stripPrefix: %t}]", path, target, strip))
}

func port(t *testing.T, server *httptest.Server) int {
	t.Helper()
	u, _ := url.Parse(server.URL)
	p, err := strconv.Atoi(u.Port())
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// get sends a request without following redirects and returns the body.
func get(t *testing.T, rawURL string, edit func(*http.Request)) (*http.Response, string) {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, rawURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	if edit != nil {
		edit(req)
	}
	resp, err := http.DefaultTransport.RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp, string(body)
}

func withHost(host string) func(*http.Request) {
	return func(r *http.Request) { r.Host = host }
}

func echoRequest(w http.ResponseWriter, r *http.Request) {
	_ = json.NewEncoder(w).Encode(map[string]any{"uri": r.RequestURI, "host": r.Host, "header": r.Header})
}

type echoed struct {
	URI    string
	Host   string
	Header http.Header
}

func decodeEcho(t *testing.T, body string) (e echoed) {
	t.Helper()
	if err := json.Unmarshal([]byte(body), &e); err != nil {
		t.Fatalf("not an echo response: %q", body)
	}
	return e
}

// --- Health and dashboard ---

func TestHealth(t *testing.T) {
	proxy := startProxy(t, &Config{})
	resp, body := get(t, proxy.URL+"/health", nil)
	var result map[string]string
	if err := json.Unmarshal([]byte(body), &result); err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != 200 || result["status"] != "healthy" || result["timestamp"] == "" {
		t.Errorf("unexpected health response: %d %s", resp.StatusCode, body)
	}
}

func TestDashboard(t *testing.T) {
	proxy := startProxy(t, &Config{
		PageTitle: "My Title",
		SubTitle:  "My Subtitle",
		ProxyList: mustProxyList(t, `proxyList:
  - {name: Link, path: uuid}
  - {name: Route, path: /app, target: "http://app.test", stripPrefix: true, icon: "X1"}
  - {name: "<script>", path: /x}`),
	})
	resp, body := get(t, proxy.URL+"/", nil)
	for _, want := range []string{"My Title", "My Subtitle", `href="/uuid"`, `href="/app/"`, ">X1<", "&lt;script&gt;"} {
		if !strings.Contains(body, want) {
			t.Errorf("dashboard is missing %q", want)
		}
	}
	if strings.Contains(body, "<script") {
		t.Error("dashboard must not contain scripts")
	}
	for _, name := range []string{"Content-Security-Policy", "X-Content-Type-Options", "X-Frame-Options"} {
		if resp.Header.Get(name) == "" {
			t.Errorf("missing header %s", name)
		}
	}
}

func TestDashboard_Empty(t *testing.T) {
	_, body := get(t, startProxy(t, &Config{}).URL+"/", nil)
	if !strings.Contains(body, "No proxies configured") {
		t.Error("expected the empty message")
	}
}

// --- Routing ---

func TestRoute_ForwardsToItsTarget(t *testing.T) {
	backend := startBackend(t, echoRequest)
	tests := []struct {
		name, target, request, wantURI string
		strip                          bool
	}{
		{"keeps prefix", backend.URL, "/api/users?q=a;b", "/api/users?q=a;b", false},
		{"exact path", backend.URL, "/api", "/api", false},
		{"strips prefix", backend.URL, "/api/users?q=1", "/users?q=1", true},
		{"strips to root", backend.URL, "/api", "/", true},
		{"joins base path", backend.URL + "/v1", "/api/users", "/v1/users", true},
		{"keeps encoding", backend.URL, "/api/a%2Fb", "/a%2Fb", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			proxy := startProxy(t, &Config{ProxyList: route(t, "/api", tt.target, tt.strip)})
			_, body := get(t, proxy.URL+tt.request, nil)
			got := decodeEcho(t, body)
			if got.URI != tt.wantURI {
				t.Errorf("backend got %q, want %q", got.URI, tt.wantURI)
			}
			if "http://"+got.Host != backend.URL {
				t.Errorf("backend got Host %q, want its own", got.Host)
			}
			if prefix := got.Header.Get("X-Forwarded-Prefix"); (prefix == "/api") != tt.strip {
				t.Errorf("unexpected X-Forwarded-Prefix %q", prefix)
			}
		})
	}
}

func TestRoute_MatchesWholeSegmentsLongestFirst(t *testing.T) {
	named := func(name string) string {
		return startBackend(t, func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, name) }).URL
	}
	proxy := startProxy(t, &Config{ProxyList: mustProxyList(t, fmt.Sprintf(`proxyList:
  - {name: A, path: /api, target: %s}
  - {name: B, path: /api/admin, target: %s}`, named("general"), named("admin")))})

	for path, want := range map[string]string{"/api/x": "general", "/api/admin/x": "admin", "/api/administrator": "general"} {
		if _, body := get(t, proxy.URL+path, nil); body != want {
			t.Errorf("%s went to %q, want %q", path, body, want)
		}
	}
	if resp, _ := get(t, proxy.URL+"/apiary", nil); resp.StatusCode != http.StatusNotFound {
		t.Errorf("/apiary must not match /api, got %d", resp.StatusCode)
	}
}

func TestRoute_RejectsEncodedTraversal(t *testing.T) {
	backend := startBackend(t, echoRequest)
	proxy := startProxy(t, &Config{ProxyList: route(t, "/api", backend.URL+"/public", true)})
	resp, body := get(t, proxy.URL+"/api/..%2fprivate", nil)
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("got %d %s, want 400", resp.StatusCode, body)
	}
}

func TestHostHeader_IsNotAnOpenProxy(t *testing.T) {
	var hits atomic.Int32
	backend := startBackend(t, func(w http.ResponseWriter, r *http.Request) { hits.Add(1) })
	for _, allowed := range [][]string{nil, {"api.example.com"}, {"*"}} {
		proxy := startProxy(t, &Config{TargetPort: port(t, backend), AllowedHosts: allowed})
		for _, host := range []string{"127.0.0.1", "localhost", "LOCALHOST.", "[::ffff:127.0.0.1]:80", "0.0.0.0", "[::1]"} {
			if resp, _ := get(t, proxy.URL+"/x", withHost(host)); resp.StatusCode != http.StatusNotFound {
				t.Errorf("allowed=%v host=%s: got %d, want 404", allowed, host, resp.StatusCode)
			}
		}
	}
	if hits.Load() != 0 {
		t.Errorf("backend was reached %d times", hits.Load())
	}
}

func TestHostHeader_AllowedHost(t *testing.T) {
	backend := startBackend(t, echoRequest)
	proxy := startProxy(t, &Config{TargetPort: port(t, backend), AllowedHosts: []string{"127.0.0.1"}})
	_, body := get(t, proxy.URL+"/path", withHost("127.0.0.1:1234"))
	if got := decodeEcho(t, body); got.Host != "127.0.0.1:1234" || got.URI != "/path" {
		t.Errorf("unexpected backend request: %+v", got)
	}
}

func TestHostAllowed(t *testing.T) {
	allowed := []string{"api.example.com", "*.example.org"}
	for name, want := range map[string]bool{
		"api.example.com": true, "example.com": false, "xapi.example.com": false,
		"a.example.org": true, "a.b.example.org": true, "example.org": false, "badexample.org": false,
	} {
		if got := hostAllowed(allowed, name); got != want {
			t.Errorf("hostAllowed(%q) = %t, want %t", name, got, want)
		}
	}
	if !hostAllowed([]string{"*"}, "anything.test") {
		t.Error("* must allow any public name")
	}
}

func TestDefaultTarget_HandlesAnyHost(t *testing.T) {
	backend := startBackend(t, echoRequest)
	proxy := startProxy(t, &Config{TargetHost: "127.0.0.1", TargetPort: port(t, backend)})
	for _, host := range []string{"localhost:8080", "proxy.example.com"} {
		_, body := get(t, proxy.URL+"/uuid", withHost(host))
		if got := decodeEcho(t, body); got.URI != "/uuid" || "http://"+got.Host != backend.URL {
			t.Errorf("host %s: unexpected backend request: %+v", host, got)
		}
	}
}

func TestDefaultTarget_UsesSNI(t *testing.T) {
	var serverName atomic.Value
	backend := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		serverName.Store(r.TLS.ServerName)
	}))
	backend.StartTLS()
	t.Cleanup(backend.Close)
	proxy := startProxy(t, &Config{TargetScheme: "https", TargetHost: "127.0.0.1", TargetPort: port(t, backend), SNI: "sni.test", SkipTLSVerify: true})
	if resp, _ := get(t, proxy.URL+"/x", nil); resp.StatusCode != 200 {
		t.Fatalf("got %d", resp.StatusCode)
	}
	if serverName.Load() != "sni.test" {
		t.Errorf("backend saw SNI %q", serverName.Load())
	}
}

func TestBackendCertificateIsVerified(t *testing.T) {
	backend := httptest.NewTLSServer(http.HandlerFunc(echoRequest))
	t.Cleanup(backend.Close)
	proxy := startProxy(t, &Config{ProxyList: route(t, "/api", backend.URL, false)})
	if resp, _ := get(t, proxy.URL+"/api", nil); resp.StatusCode != http.StatusBadGateway {
		t.Errorf("got %d, want 502 for an untrusted certificate", resp.StatusCode)
	}
}

// --- Proxy behavior ---

func TestConnectionsAreReused(t *testing.T) {
	var conns atomic.Int32
	backend := httptest.NewUnstartedServer(http.HandlerFunc(echoRequest))
	backend.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateNew {
			conns.Add(1)
		}
	}
	backend.Start()
	t.Cleanup(backend.Close)

	proxy := startProxy(t, &Config{TargetPort: port(t, backend), AllowedHosts: []string{"127.0.0.1"}, ProxyList: route(t, "/api", backend.URL, false)})
	for range 10 {
		get(t, proxy.URL+"/api", nil)
		get(t, proxy.URL+"/by-host", withHost("127.0.0.1"))
	}
	if n := conns.Load(); n > 2 {
		t.Errorf("20 sequential requests opened %d connections", n)
	}
}

func TestWebSocketUpgrade(t *testing.T) {
	backend := startBackend(t, func(w http.ResponseWriter, r *http.Request) {
		conn, rw, err := http.NewResponseController(w).Hijack()
		if err != nil {
			return
		}
		defer conn.Close()
		fmt.Fprint(conn, "HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n\r\n")
		line, _ := rw.ReadString('\n')
		fmt.Fprint(conn, "echo "+line)
	})
	proxy := startProxy(t, &Config{ProxyList: route(t, "/ws", backend.URL, false)})

	conn, err := net.Dial("tcp", strings.TrimPrefix(proxy.URL, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	fmt.Fprint(conn, "GET /ws HTTP/1.1\r\nHost: proxy\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n\r\n")
	reader := bufio.NewReader(conn)
	resp, err := http.ReadResponse(reader, nil)
	if err != nil || resp.StatusCode != http.StatusSwitchingProtocols {
		t.Fatalf("upgrade failed: %v %v", resp, err)
	}
	fmt.Fprint(conn, "hello\n")
	if line, _ := reader.ReadString('\n'); line != "echo hello\n" {
		t.Errorf("got %q", line)
	}
}

func TestEventStream_IsImmediateAndOutlivesTimeouts(t *testing.T) {
	release := make(chan struct{})
	backend := startBackend(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: one\n")
		_ = http.NewResponseController(w).Flush()
		select {
		case <-release:
		case <-r.Context().Done():
			return
		}
		fmt.Fprint(w, "data: two\n")
	})
	const timeout = 300 * time.Millisecond
	proxy := startProxy(t, &Config{ProxyList: route(t, "/events", backend.URL, false), ReadTimeout: timeout, WriteTimeout: timeout})

	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Get(proxy.URL + "/events")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	reader := bufio.NewReader(resp.Body)
	// The backend waits for release, so this only arrives if it was flushed.
	if line, err := reader.ReadString('\n'); line != "data: one\n" {
		t.Fatalf("first event: %q %v", line, err)
	}
	time.Sleep(3 * timeout)
	close(release)
	if line, err := reader.ReadString('\n'); line != "data: two\n" {
		t.Errorf("stream was cut by the server timeouts: %q %v", line, err)
	}
}

func TestForwardedHeaders(t *testing.T) {
	backend := startBackend(t, echoRequest)
	for _, trust := range []bool{false, true} {
		proxy := startProxy(t, &Config{ProxyList: route(t, "/api", backend.URL, false), TrustForwardedHeaders: trust})
		_, body := get(t, proxy.URL+"/api", func(r *http.Request) {
			r.Host = "proxy.test"
			r.Header.Set("X-Forwarded-For", "6.6.6.6")
			r.Header.Set("X-Forwarded-Proto", "https")
			r.Header.Set("X-Forwarded-Host", "public.test")
			r.Header.Set("X-Forwarded-Prefix", "/fake")
		})
		h := decodeEcho(t, body).Header
		got := []string{h.Get("X-Forwarded-For"), h.Get("X-Forwarded-Proto"), h.Get("X-Forwarded-Host")}
		want := []string{"127.0.0.1", "http", "proxy.test"}
		if trust {
			want = []string{"6.6.6.6, 127.0.0.1", "https", "public.test"}
		} else if h.Get("X-Forwarded-Prefix") != "" {
			t.Error("client-supplied X-Forwarded-Prefix must be dropped")
		}
		if fmt.Sprint(got) != fmt.Sprint(want) {
			t.Errorf("trust=%t: got %v, want %v", trust, got, want)
		}
	}
}

func TestRewriteLocation(t *testing.T) {
	tests := []struct{ name, location, target, prefix, want string }{
		{"absolute", "https://app.test/login?a=1#top", "https://app.test", "", "/login?a=1#top"},
		{"absolute with prefix", "https://app.test/login", "https://app.test", "/app", "/app/login"},
		{"absolute without path", "https://app.test", "https://app.test", "/app", "/app/"},
		{"path with prefix", "/login", "https://app.test", "/app", "/app/login"},
		{"path without prefix", "/login", "https://app.test", "", "/login"},
		{"relative", "next?a=1", "https://app.test", "/app", "next?a=1"},
		{"www variant", "https://www.app.test/x", "https://app.test", "", "/x"},
		{"base path", "https://app.test/v1/x", "https://app.test/v1", "/app", "/app/x"},
		{"outside base path", "https://app.test/v10/x", "https://app.test/v1", "/app", "https://app.test/v10/x"},
		{"other host", "https://login.test/x", "https://app.test", "/app", "https://login.test/x"},
		{"other port", "https://app.test:9000/x", "https://app.test", "/app", "https://app.test:9000/x"},
		{"never protocol-relative", "https://app.test//evil.test", "https://app.test", "", "/evil.test"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			target, _ := url.Parse(tt.target)
			if got := rewriteLocation(tt.location, target, tt.prefix); got != tt.want {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestRedirectStaysOnProxy(t *testing.T) {
	backend := startBackend(t, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://"+r.Host+"/login", http.StatusFound)
	})
	proxy := startProxy(t, &Config{ProxyList: route(t, "/app", backend.URL, true)})
	resp, _ := get(t, proxy.URL+"/app/", nil)
	if got := resp.Header.Get("Location"); resp.StatusCode != http.StatusFound || got != "/app/login" {
		t.Errorf("got %d %q", resp.StatusCode, got)
	}
}

// --- Authentication ---

func TestBasicAuth(t *testing.T) {
	backend := startBackend(t, echoRequest)
	proxy := startProxy(t, &Config{ProxyList: route(t, "/api", backend.URL, false), BasicAuthUser: "admin", BasicAuthPassword: "secret"})

	login := func(user, password string) func(*http.Request) {
		return func(r *http.Request) { r.SetBasicAuth(user, password) }
	}
	for _, path := range []string{"/", "/api", "/other"} {
		for _, edit := range []func(*http.Request){nil, login("admin", "wrong"), login("wrong", "secret"), login("", "")} {
			resp, _ := get(t, proxy.URL+path, edit)
			if resp.StatusCode != http.StatusUnauthorized || resp.Header.Get("WWW-Authenticate") == "" {
				t.Errorf("%s: got %d, want a 401 challenge", path, resp.StatusCode)
			}
		}
	}
	if resp, _ := get(t, proxy.URL+"/health", nil); resp.StatusCode != 200 {
		t.Errorf("/health must stay open, got %d", resp.StatusCode)
	}
	if resp, _ := get(t, proxy.URL+"/", login("admin", "secret")); resp.StatusCode != 200 {
		t.Errorf("valid login got %d", resp.StatusCode)
	}
	_, body := get(t, proxy.URL+"/api", login("admin", "secret"))
	if decodeEcho(t, body).Header.Get("Authorization") != "" {
		t.Error("the proxy password was sent to the backend")
	}
}

func TestAuthorizationIsForwardedWithoutBasicAuth(t *testing.T) {
	backend := startBackend(t, echoRequest)
	proxy := startProxy(t, &Config{ProxyList: route(t, "/api", backend.URL, false)})
	_, body := get(t, proxy.URL+"/api", func(r *http.Request) { r.Header.Set("Authorization", "Bearer abc") })
	if got := decodeEcho(t, body).Header.Get("Authorization"); got != "Bearer abc" {
		t.Errorf("got %q", got)
	}
}

// --- Configuration ---

func TestParseProxyList(t *testing.T) {
	list := mustProxyList(t, `proxyList:
  - {name: API, path: api}
  - {name: App, path: /app/, target: "https://app.test:8443/base", stripPrefix: true, icon: "👤"}`)
	api, app := list.ProxyList[0], list.ProxyList[1]
	if api.Path != "/api" || api.Icon == "" || api.targetURL != nil {
		t.Errorf("unexpected entry: %+v", api)
	}
	if app.Path != "/app" || app.Icon != "👤" || app.targetURL.Host != "app.test:8443" {
		t.Errorf("unexpected entry: %+v", app)
	}
	if list := mustProxyList(t, ""); len(list.ProxyList) != 0 {
		t.Error("expected an empty list")
	}
}

func TestParseProxyList_Errors(t *testing.T) {
	for name, yaml := range map[string]string{
		"bad YAML":            "not: [valid: yaml: {{",
		"unknown field":       "proxyList: [{name: A, path: /a, tarket: 'http://a.test'}]",
		"no path":             "proxyList: [{name: A}]",
		"no scheme":           "proxyList: [{name: A, path: /a, target: a.test}]",
		"bad scheme":          "proxyList: [{name: A, path: /a, target: 'ftp://a.test'}]",
		"credentials":         "proxyList: [{name: A, path: /a, target: 'http://u:p@a.test'}]",
		"root path":           "proxyList: [{name: A, path: /, target: 'http://a.test'}]",
		"health path":         "proxyList: [{name: A, path: /health, target: 'http://a.test'}]",
		"wildcard path":       "proxyList: [{name: A, path: '/{x}', target: 'http://a.test'}]",
		"dot segments":        "proxyList: [{name: A, path: /a/../b, target: 'http://a.test'}]",
		"strip but no target": "proxyList: [{name: A, path: /a, stripPrefix: true}]",
		"duplicate":           "proxyList: [{name: A, path: /a, target: 'http://a.test'}, {name: B, path: /a/, target: 'http://b.test'}]",
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := parseProxyList(yaml); err == nil {
				t.Error("expected an error")
			}
		})
	}
}

func TestParseConfig(t *testing.T) {
	t.Setenv("LISTEN_PORT", "9000")
	t.Setenv("TARGET_HOST", "env.test")
	t.Setenv("ALLOWED_HOSTS", "API.example.com., *.example.org")
	t.Setenv("PROXY_LIST", "./examples/proxies.yaml")
	c, err := parseConfig([]string{"-target-host=flag.test", "-read-timeout=5"})
	if err != nil {
		t.Fatal(err)
	}
	if c.ListenPort != 9000 || c.TargetHost != "flag.test" || c.ReadTimeout != 5*time.Second || c.TargetPort != 443 {
		t.Errorf("unexpected config: %+v", c)
	}
	if fmt.Sprint(c.AllowedHosts) != "[api.example.com *.example.org]" {
		t.Errorf("unexpected allowed hosts: %v", c.AllowedHosts)
	}
	if len(c.ProxyList.ProxyList) == 0 {
		t.Error("the example proxy list was not loaded")
	}
}

func TestParseConfig_Errors(t *testing.T) {
	for env, value := range map[string]string{
		"SKIP_TLS_VERIFY": "flase",
		"LISTEN_PORT":     "abc",
		"TARGET_PORT":     "70000",
		"TARGET_SCHEME":   "ftp",
		"TARGET_HOST":     "https://a.test",
		"ALLOWED_HOSTS":   "https://a.test",
		"LOG_LEVEL":       "loud",
		"READ_TIMEOUT":    "-1",
		"PROXY_LIST":      "./missing.yaml",
		"BASIC_AUTH_USER": "admin", // Without a password
	} {
		t.Run(env, func(t *testing.T) {
			t.Setenv(env, value)
			if _, err := parseConfig(nil); err == nil {
				t.Errorf("%s=%s was accepted", env, value)
			}
		})
	}
}

// --- Lifecycle ---

func TestStartHealthCheckAndStop(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	config := &Config{ListenPort: listener.Addr().(*net.TCPAddr).Port, LogLevel: slog.LevelError}
	listener.Close()

	if checkHealth(config) == nil {
		t.Error("health check passed with no server running")
	}
	ps, err := NewProxyServer(config)
	if err != nil {
		t.Fatal(err)
	}
	errCh := make(chan error, 1)
	go func() { errCh <- ps.Start() }()

	deadline := time.Now().Add(5 * time.Second)
	for checkHealth(config) != nil {
		if time.Now().After(deadline) {
			t.Fatal("server did not become healthy")
		}
		time.Sleep(10 * time.Millisecond)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := ps.Stop(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-errCh; err != http.ErrServerClosed {
		t.Errorf("unexpected server error: %v", err)
	}
}
