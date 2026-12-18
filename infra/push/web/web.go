package web

import (
	"log/slog"
	"net/http"
	"sync"
)

const Name = "web"

// Provider is the web push driver: proxy mode for proxy-token devices, direct VAPID mode otherwise.
type Provider struct {
	log    *slog.Logger
	client *http.Client

	decrypter Decrypter
	signers   sync.Map // appID+sealed key -> base64url private key
}

func NewProvider(log *slog.Logger) *Provider {
	return &Provider{
		log:    log.With("component", "push.web"),
		client: &http.Client{Timeout: requestTimeout},
	}
}

func (p *Provider) Name() string { return Name }
