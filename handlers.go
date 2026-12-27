package main

import (
	"bytes"
	"fmt"
	"net/http"
	"time"
)

// healthHandler provides a health check endpoint for monitoring and Kubernetes probes.
func (ps *ProxyServer) healthHandler(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	fmt.Fprintf(w, `{"status":"healthy","timestamp":"%s"}`, time.Now().UTC().Format(time.RFC3339))
}

// dashboardHandler serves the HTML page with the list of available proxies.
func (ps *ProxyServer) dashboardHandler(w http.ResponseWriter, r *http.Request) {
	var page bytes.Buffer
	if err := ps.template.Execute(&page, ps.config); err != nil {
		ps.logger.Error("Failed to execute template", "error", err)
		http.Error(w, "Internal Server Error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = page.WriteTo(w)
}

// defaultHandler handles requests that match no proxy list route: first by an
// allowed Host header, then with the default target.
func (ps *ProxyServer) defaultHandler(w http.ResponseWriter, r *http.Request) {
	if target := ps.hostTarget(r.Host); target != nil {
		ps.proxyTo(upstream{target: target, preserveHost: true, transport: ps.transport}).ServeHTTP(w, r)
		return
	}
	if ps.defaultProxy != nil {
		ps.defaultProxy.ServeHTTP(w, r)
		return
	}
	http.Error(w, "No route for this host and path", http.StatusNotFound)
}
