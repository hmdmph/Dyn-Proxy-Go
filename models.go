package main

import (
	"errors"
	"fmt"
	"math/rand"
	"net/url"
	"path"
	"regexp"
	"strings"

	"gopkg.in/yaml.v2"
)

// ProxyEntry is one dashboard card and, when Target is set, one proxy route.
type ProxyEntry struct {
	Name        string `yaml:"name"`
	Path        string `yaml:"path"`
	Target      string `yaml:"target"`      // Backend URL; empty means the default target
	StripPrefix bool   `yaml:"stripPrefix"` // Remove Path before forwarding
	Icon        string `yaml:"icon"`        // Random if empty

	targetURL *url.URL
}

// Link is the address the dashboard card points to.
func (e ProxyEntry) Link() string {
	if e.StripPrefix {
		// The backend sees this as its root, so relative links need the slash.
		return e.Path + "/"
	}
	return e.Path
}

// ProxyListConfig represents the proxy list configuration
type ProxyListConfig struct {
	ProxyList []ProxyEntry `yaml:"proxyList"`
}

// getRandomIcon returns a random icon emoji for proxy boxes
func getRandomIcon() string {
	icons := []string{
		"🌐", "🔗", "🚀", "⚡", "🔧", "🛠️", "📡", "🔌",
		"💻", "🖥️", "📱", "⭐", "🎯", "🔥", "💎", "🎨",
		"🎪", "🎭", "🎨", "🎯", "🎲", "🎳", "🎮", "🎸",
		"🎵", "🎶", "🎺", "🎻", "🥁", "🎹", "🎤", "🎧",
		"🛰️", "📶", "🧭", "🗺️", "🌏", "🧩", "📚", "🦉",
		"📦", "🧰", "🧠", "🧪", "🔬", "🔭", "🧱", "🧲",
		"🗝️", "🔒", "🔑", "🛡️", "⚙️", "🪛", "🔩", "🧵",
		"🧶", "🪄", "🕹️", "🎬", "📣", "📢", "📝", "📌",
		"📍", "📎", "📚", "🗂️", "📊", "📈", "📉", "🗃️",
		"☁️", "🌦️", "🌈", "🌙", "✨", "💡", "🔋", "🔍",
		"🧿", "🧸", "🦾", "🤖", "🦄", "🐳", "🦉", "🦅",
	}
	return icons[rand.Intn(len(icons))]
}

// routePath limits routes to plain path segments, which are always safe to
// register as http.ServeMux patterns.
var routePath = regexp.MustCompile(`^(/[A-Za-z0-9._~-]+)+$`)

// parseProxyList parses and validates the YAML proxy list.
func parseProxyList(yamlContent string) (*ProxyListConfig, error) {
	var config ProxyListConfig
	if err := yaml.UnmarshalStrict([]byte(yamlContent), &config); err != nil {
		return nil, fmt.Errorf("failed to parse proxy list YAML: %w", err)
	}

	seen := map[string]bool{}
	for i := range config.ProxyList {
		entry := &config.ProxyList[i]
		if err := entry.normalize(); err != nil {
			return nil, fmt.Errorf("proxy list entry %d (%q): %w", i+1, entry.Name, err)
		}
		if entry.targetURL != nil {
			if seen[entry.Path] {
				return nil, fmt.Errorf("proxy list entry %d (%q): duplicate path %s", i+1, entry.Name, entry.Path)
			}
			seen[entry.Path] = true
		}
	}
	return &config, nil
}

func (e *ProxyEntry) normalize() error {
	if e.Icon == "" {
		e.Icon = getRandomIcon()
	}
	e.Path = strings.TrimSpace(e.Path)
	if e.Path == "" {
		return errors.New("path is required")
	}
	if !strings.HasPrefix(e.Path, "/") {
		e.Path = "/" + e.Path
	}

	if e.Target == "" {
		if e.StripPrefix {
			return errors.New("stripPrefix needs a target")
		}
		return nil // Only a link; the default target handles it
	}

	e.Path = strings.TrimRight(e.Path, "/")
	if !routePath.MatchString(e.Path) || path.Clean(e.Path) != e.Path {
		return fmt.Errorf("path %q must be plain segments such as /api or /team/api", e.Path)
	}
	if e.Path == "/health" {
		return errors.New("path /health is reserved")
	}

	target, err := url.Parse(e.Target)
	if err != nil {
		return errors.New("target is not a valid URL")
	}
	if (target.Scheme != "http" && target.Scheme != "https") || target.Hostname() == "" {
		return errors.New("target must look like https://host[:port][/path]")
	}
	if target.User != nil || target.RawQuery != "" || target.Fragment != "" {
		return errors.New("target must not contain credentials, a query or a fragment")
	}
	e.targetURL = target
	return nil
}
