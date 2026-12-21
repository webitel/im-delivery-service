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
	client *http.Client // admin-configured proxy
	direct *http.Client // client-supplied push endpoints

	decrypter Decrypter
	signers   sync.Map // appID+sealed key -> base64url private key
}

func NewProvider(log *slog.Logger) *Provider {
	return &Provider{
		log:    log.With("component", "push.web"),
		client: newClient(nil),
		direct: newClient(nil),
	}
}

// WithPublicOnly makes direct mode refuse non-public push endpoint addresses.
func (p *Provider) WithPublicOnly() *Provider {
	p.direct = newClient(&http.Transport{
		DialContext: publicDialer().DialContext,
	})

	return p
}

// newClient never follows redirects: a 3xx from a push service is a failed send.
func newClient(transport http.RoundTripper) *http.Client {
	return &http.Client{
		Timeout:   requestTimeout,
		Transport: transport,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

func (p *Provider) Name() string { return Name }
