package web

import (
	"log/slog"
	"net/http"
)

const Name = "web"

// Provider is the web push driver (proxy mode for proxy-token devices).
type Provider struct {
	log    *slog.Logger
	client *http.Client
}

func NewProvider(log *slog.Logger) *Provider {
	return &Provider{
		log:    log.With("component", "push.web"),
		client: &http.Client{Timeout: requestTimeout},
	}
}

func (p *Provider) Name() string { return Name }
