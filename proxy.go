package flint

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"slices"
	"strings"
	"time"
	"unicode"

	laravel "go.laravel.com"
)

// ProxyMode selects how Flint configures Laravel's trusted reverse proxy list.
type ProxyMode uint8

const (
	// ProxyOff disables trusting forwarded headers (direct connection).
	ProxyOff ProxyMode = iota
	// ProxyExplicit trusts the explicitly supplied IP addresses or CIDRs.
	ProxyExplicit
	// ProxyDokploy resolves the dokploy-traefik container alias to a single private IP.
	ProxyDokploy
)

const dokployProxyAlias = "dokploy-traefik"

// ProxyConfig configures reverse-proxy trust for a Laravel Go application.
type ProxyConfig struct {
	Mode ProxyMode
	// Addresses lists explicit proxy IPs or CIDRs when Mode is ProxyExplicit.
	Addresses []string
	// TrustedHeaders optionally restricts which forwarded headers Laravel accepts
	// from trusted proxies (for example, X-Forwarded-For and X-Forwarded-Proto).
	TrustedHeaders []string
	// Alias overrides the DNS alias resolved in ProxyDokploy mode (defaults to dokploy-traefik).
	Alias string
	// LookupTimeout bounds DNS lookup in ProxyDokploy mode (defaults to 2s).
	LookupTimeout time.Duration
	// FailOnLookupError causes ConfigureTrustedProxies to return an error instead of
	// logging a warning and leaving proxies empty when Dokploy DNS lookup fails.
	FailOnLookupError bool
	// Lookup optionally replaces net.DefaultResolver.LookupNetIP in tests.
	Lookup func(ctx context.Context, network, host string) ([]netip.Addr, error)
}

// ProxyConfigFromEnv parses a TRUSTED_PROXIES environment variable value into a ProxyConfig.
// An empty string returns ProxyOff; "dokploy-traefik" selects ProxyDokploy; any other
// comma- or whitespace-separated list selects ProxyExplicit.
func ProxyConfigFromEnv(raw string, failOnLookupError bool) ProxyConfig {
	proxies := strings.FieldsFunc(raw, func(r rune) bool { return r == ',' || unicode.IsSpace(r) })
	if len(proxies) == 0 {
		return ProxyConfig{Mode: ProxyOff}
	}
	if len(proxies) == 1 && proxies[0] == dokployProxyAlias {
		return ProxyConfig{
			Mode:              ProxyDokploy,
			Alias:             dokployProxyAlias,
			FailOnLookupError: failOnLookupError,
		}
	}
	return ProxyConfig{
		Mode:      ProxyExplicit,
		Addresses: proxies,
	}
}

// ConfigureTrustedProxies applies cfg to Laravel's middleware stack.
func ConfigureTrustedProxies(m *laravel.Middleware, cfg ProxyConfig) error {
	return ConfigureTrustedProxiesContext(context.Background(), m, cfg)
}

// ConfigureTrustedProxiesContext applies cfg to Laravel's middleware stack using ctx
// for any DNS resolution required in ProxyDokploy mode.
func ConfigureTrustedProxiesContext(ctx context.Context, m *laravel.Middleware, cfg ProxyConfig) error {
	if m == nil {
		return errors.New("flint: middleware stack is required")
	}
	switch cfg.Mode {
	case ProxyOff:
		m.TrustedProxies = nil
		m.TrustedHeaders = nil
		return nil
	case ProxyExplicit:
		addresses := make([]string, 0, len(cfg.Addresses))
		for _, raw := range cfg.Addresses {
			for part := range strings.FieldsFuncSeq(raw, func(r rune) bool { return r == ',' || unicode.IsSpace(r) }) {
				addresses = append(addresses, part)
			}
		}
		m.TrustedProxies = addresses
		m.TrustedHeaders = slices.Clone(cfg.TrustedHeaders)
		return nil
	case ProxyDokploy:
		alias := strings.TrimSpace(cfg.Alias)
		if alias == "" {
			alias = dokployProxyAlias
		}
		timeout := cfg.LookupTimeout
		if timeout <= 0 {
			timeout = 2 * time.Second
		}
		lookup := cfg.Lookup
		if lookup == nil {
			lookup = net.DefaultResolver.LookupNetIP
		}
		lookupCtx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		resolved, err := resolveDokployProxy(lookupCtx, alias, lookup)
		if err != nil {
			if cfg.FailOnLookupError {
				return fmt.Errorf("flint: resolve Dokploy proxy %q: %w", alias, err)
			}
			slog.Warn("Could not discover the Dokploy proxy. Set TRUSTED_PROXIES to the proxy IP or CIDR.",
				"proxy", alias, "error", err)
			return nil
		}
		m.TrustedProxies = resolved
		m.TrustedHeaders = slices.Clone(cfg.TrustedHeaders)
		slog.Info("Trusting the detected Dokploy proxy", "proxy", resolved[0])
		return nil
	default:
		return fmt.Errorf("flint: unsupported proxy mode %d", cfg.Mode)
	}
}

func resolveDokployProxy(
	ctx context.Context, alias string, lookup func(context.Context, string, string) ([]netip.Addr, error),
) ([]string, error) {
	addresses, err := lookup(ctx, "ip", alias)
	if err != nil {
		return nil, err
	}
	var peer netip.Addr
	for _, address := range addresses {
		address = address.Unmap()
		if !address.IsPrivate() || (peer.IsValid() && address != peer) {
			return nil, errors.New("the Dokploy proxy must resolve to a single private IP")
		}
		peer = address
	}
	if !peer.IsValid() {
		return nil, errors.New("no IP address found for the Dokploy proxy")
	}
	return []string{peer.String()}, nil
}
