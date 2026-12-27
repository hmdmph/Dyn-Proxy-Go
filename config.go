package main

import (
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/netip"
	"os"
	"strings"
	"time"
)

// Config holds all configuration parameters for the dyn-proxy-go service.
type Config struct {
	// Server
	ListenPort   int
	ReadTimeout  time.Duration
	WriteTimeout time.Duration
	IdleTimeout  time.Duration
	EnableTLS    bool // Serve HTTPS instead of HTTP
	TLSCertFile  string
	TLSKeyFile   string

	// Default target, used when no proxy list entry matches. Empty means "none".
	TargetHost    string
	TargetPort    int
	TargetScheme  string
	SNI           string // TLS server name for the default target (defaults to TargetHost)
	SkipTLSVerify bool   // Do not verify backend certificates

	// Security
	AllowedHosts          []string // Hosts clients may select with the Host header
	TrustForwardedHeaders bool     // Keep X-Forwarded-* headers sent by the client
	BasicAuthUser         string
	BasicAuthPassword     string

	// Logging
	LogLevel slog.Level

	// Dashboard
	PageTitleIcon string
	PageTitle     string
	SubTitle      string
	PageGradient  string
	ProxyList     *ProxyListConfig

	// HealthCheck makes the binary probe a running instance and exit.
	HealthCheck bool
}

// envNames lists the flags whose environment variable is not simply the flag
// name in upper case with underscores (-target-host -> TARGET_HOST).
var envNames = map[string]string{
	"port":     "LISTEN_PORT",
	"tls-cert": "TLS_CERT_FILE",
	"tls-key":  "TLS_KEY_FILE",
}

// parseConfig reads the configuration. Flags win over environment variables,
// which win over defaults. Any invalid value is an error, so that a typo in a
// security setting can never silently fall back to a default.
func parseConfig(args []string) (*Config, error) {
	c := &Config{}
	fs := flag.NewFlagSet("dyn-proxy-go", flag.ContinueOnError)

	fs.IntVar(&c.ListenPort, "port", 8080, "Port to listen on")
	fs.StringVar(&c.TargetHost, "target-host", "", "Default target host, used when no proxy list entry matches")
	fs.IntVar(&c.TargetPort, "target-port", 443, "Port for the default target and allowed hosts")
	fs.StringVar(&c.TargetScheme, "target-scheme", "https", "Scheme for the default target and allowed hosts (http/https)")
	fs.StringVar(&c.SNI, "sni", "", "TLS server name for the default target (defaults to target-host)")
	fs.BoolVar(&c.SkipTLSVerify, "skip-tls-verify", false, "Skip backend TLS certificate verification (use with caution)")
	allowedHosts := fs.String("allowed-hosts", "", "Comma-separated hosts that clients may select with the Host header, e.g. api.example.com,*.example.org")
	fs.BoolVar(&c.TrustForwardedHeaders, "trust-forwarded-headers", false, "Keep incoming X-Forwarded-* headers (only behind a trusted proxy)")
	fs.BoolVar(&c.EnableTLS, "enable-tls", false, "Serve HTTPS")
	fs.StringVar(&c.TLSCertFile, "tls-cert", "/etc/certs/tls.crt", "Path to TLS certificate file")
	fs.StringVar(&c.TLSKeyFile, "tls-key", "/etc/certs/tls.key", "Path to TLS private key file")
	fs.TextVar(&c.LogLevel, "log-level", slog.LevelInfo, "Log level (debug, info, warn, error)")
	proxyList := fs.String("proxy-list", "", "Proxy list: inline YAML, or a file path starting with / or .")
	fs.StringVar(&c.PageTitle, "page-title", "", "Dashboard title")
	fs.StringVar(&c.SubTitle, "sub-title", "", "Dashboard subtitle")
	fs.StringVar(&c.PageGradient, "page-gradient", "", "Dashboard gradient start color")
	fs.StringVar(&c.PageTitleIcon, "page-title-icon", "", "Dashboard title icon")
	readTimeout := fs.Uint("read-timeout", 30, "Read timeout in seconds")
	writeTimeout := fs.Uint("write-timeout", 30, "Write timeout in seconds")
	idleTimeout := fs.Uint("idle-timeout", 120, "Idle timeout in seconds")

	// Apply environment variables first, so that flags override them.
	var envErr error
	fs.VisitAll(func(f *flag.Flag) {
		env, ok := envNames[f.Name]
		if !ok {
			env = strings.ToUpper(strings.ReplaceAll(f.Name, "-", "_"))
		}
		if value := os.Getenv(env); value != "" {
			if err := fs.Set(f.Name, value); err != nil {
				envErr = errors.Join(envErr, fmt.Errorf("invalid %s %q: %w", env, value, err))
			}
		}
	})
	if envErr != nil {
		return nil, envErr
	}

	// Flag only: it is an action, not a setting.
	fs.BoolVar(&c.HealthCheck, "healthcheck", false, "Check that a running instance is healthy, then exit")

	if err := fs.Parse(args); err != nil {
		return nil, err
	}
	if fs.NArg() > 0 {
		return nil, fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}

	// Environment only: command lines are visible to other users of the machine.
	c.BasicAuthUser = os.Getenv("BASIC_AUTH_USER")
	c.BasicAuthPassword = os.Getenv("BASIC_AUTH_PASSWORD")

	c.ReadTimeout = time.Duration(*readTimeout) * time.Second
	c.WriteTimeout = time.Duration(*writeTimeout) * time.Second
	c.IdleTimeout = time.Duration(*idleTimeout) * time.Second

	for _, host := range strings.Split(*allowedHosts, ",") {
		if host = normalizeHostname(strings.TrimSpace(host)); host != "" {
			c.AllowedHosts = append(c.AllowedHosts, host)
		}
	}

	yamlContent, err := readProxyList(*proxyList)
	if err != nil {
		return nil, err
	}
	if c.ProxyList, err = parseProxyList(yamlContent); err != nil {
		return nil, err
	}
	return c, c.validate()
}

func (c *Config) validate() error {
	if c.ListenPort < 1 || c.ListenPort > 65535 {
		return fmt.Errorf("listen port %d is out of range", c.ListenPort)
	}
	if c.TargetPort < 1 || c.TargetPort > 65535 {
		return fmt.Errorf("target port %d is out of range", c.TargetPort)
	}
	if c.TargetScheme != "http" && c.TargetScheme != "https" {
		return fmt.Errorf("target scheme must be http or https, not %q", c.TargetScheme)
	}
	if _, err := netip.ParseAddr(c.TargetHost); err != nil && strings.ContainsAny(c.TargetHost, ":/?#@ ") {
		return fmt.Errorf("target host %q must be a plain hostname, without scheme, port or path", c.TargetHost)
	}
	for _, host := range c.AllowedHosts {
		name := strings.TrimPrefix(host, "*.")
		if _, err := netip.ParseAddr(name); err != nil && host != "*" && strings.ContainsAny(name, "*:/?#@ ") {
			return fmt.Errorf("allowed host %q must be a plain hostname, *.domain or *", host)
		}
	}
	if (c.BasicAuthUser == "") != (c.BasicAuthPassword == "") {
		return errors.New("BASIC_AUTH_USER and BASIC_AUTH_PASSWORD must be set together")
	}
	return nil
}

// readProxyList returns the proxy list YAML. A value starting with "/" or "."
// is a file path; anything else is inline YAML.
func readProxyList(value string) (string, error) {
	if !strings.HasPrefix(value, "/") && !strings.HasPrefix(value, ".") {
		return value, nil
	}
	data, err := os.ReadFile(value)
	if err != nil {
		return "", fmt.Errorf("failed to read proxy list: %w", err)
	}
	return string(data), nil
}
