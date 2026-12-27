package bootstrap

import (
	"context"
	"net/netip"

	laravel "go.laravel.com"

	"github.com/gratiflow/flint-go"
)

const dokployProxy = "dokploy-traefik"

func configureTrustedProxies(m *laravel.Middleware, configured string) {
	_ = flint.ConfigureTrustedProxies(m, flint.ProxyConfigFromEnv(configured, false))
}

func trustedProxyAddresses(
	ctx context.Context, configured string, lookup func(context.Context, string, string) ([]netip.Addr, error),
) ([]string, error) {
	cfg := flint.ProxyConfigFromEnv(configured, true)
	cfg.Lookup = lookup
	var m laravel.Middleware
	if err := flint.ConfigureTrustedProxiesContext(ctx, &m, cfg); err != nil {
		return nil, err
	}
	return m.TrustedProxies, nil
}
