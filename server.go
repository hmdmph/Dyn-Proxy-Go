package main

import (
	"context"
	"embed"
	"fmt"
	"html/template"
	"log/slog"
	"net/http"
	"os"
	"slices"
	"time"
)

//go:embed templates/dashboard.html
var templateFS embed.FS

// ProxyServer encapsulates all components needed for the HTTP proxy service.
type ProxyServer struct {
	config       *Config
	logger       *slog.Logger
	server       *http.Server
	template     *template.Template
	transport    *http.Transport // Shared by all routes
	defaultProxy http.Handler    // Forwards to TargetHost; nil if not configured
}

// NewProxyServer creates and configures a new proxy server instance.
func NewProxyServer(config *Config) (*ProxyServer, error) {
	tmpl, err := template.ParseFS(templateFS, "templates/dashboard.html")
	if err != nil {
		return nil, fmt.Errorf("failed to parse HTML template: %w", err)
	}
	if config.ProxyList == nil {
		config.ProxyList = &ProxyListConfig{}
	}

	ps := &ProxyServer{
		config:    config,
		logger:    slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: config.LogLevel})),
		template:  tmpl,
		transport: newTransport(config.SkipTLSVerify),
	}

	if config.TargetHost != "" {
		transport := ps.transport
		if config.SNI != "" && config.SNI != config.TargetHost {
			transport = newTransport(config.SkipTLSVerify)
			transport.TLSClientConfig.ServerName = config.SNI
		}
		ps.defaultProxy = ps.proxyTo(upstream{
			target:    buildTarget(config.TargetScheme, config.TargetHost, config.TargetPort),
			transport: transport,
		})
	}

	ps.server = &http.Server{
		Addr: fmt.Sprintf(":%d", config.ListenPort),
		Handler: chain(ps.routes(),
			logRequests(ps.logger),
			basicAuth(config.BasicAuthUser, config.BasicAuthPassword),
		),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       config.ReadTimeout,
		WriteTimeout:      config.WriteTimeout,
		IdleTimeout:       config.IdleTimeout,
	}
	return ps, nil
}

// routes registers all endpoints. The longest matching path wins.
func (ps *ProxyServer) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/health", ps.healthHandler)
	mux.Handle("/{$}", securityHeaders(http.HandlerFunc(ps.dashboardHandler)))

	for _, entry := range ps.config.ProxyList.ProxyList {
		if entry.targetURL == nil {
			continue
		}
		up := upstream{target: entry.targetURL, transport: ps.transport}
		if entry.StripPrefix {
			up.prefix = entry.Path
		}
		handler := http.StripPrefix(up.prefix, ps.proxyTo(up))
		mux.Handle(entry.Path, handler)
		mux.Handle(entry.Path+"/", handler)
	}

	mux.HandleFunc("/", ps.defaultHandler)
	return mux
}

// Start listens for connections until Stop is called.
func (ps *ProxyServer) Start() error {
	c := ps.config
	if c.SkipTLSVerify {
		ps.logger.Warn("Backend TLS certificates are not verified (SKIP_TLS_VERIFY)")
	}
	if slices.Contains(c.AllowedHosts, "*") {
		ps.logger.Warn("ALLOWED_HOSTS=* makes this an open proxy; do not expose it to untrusted networks")
	}
	ps.logger.Info("Starting proxy server",
		"listen_port", c.ListenPort,
		"tls", c.EnableTLS,
		"basic_auth", c.BasicAuthUser != "",
		"dashboard_entries", len(c.ProxyList.ProxyList),
		"default_target", c.TargetHost,
		"allowed_hosts", c.AllowedHosts,
	)
	if c.EnableTLS {
		return ps.server.ListenAndServeTLS(c.TLSCertFile, c.TLSKeyFile)
	}
	return ps.server.ListenAndServe()
}

// Stop gracefully shuts down the proxy server.
// It waits for active connections to finish within the provided context timeout.
func (ps *ProxyServer) Stop(ctx context.Context) error {
	return ps.server.Shutdown(ctx)
}
