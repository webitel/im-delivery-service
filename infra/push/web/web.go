package web

import (
	"log/slog"
	"net/http"
	"time"

	lru "github.com/hashicorp/golang-lru/v2"
	"golang.org/x/sync/singleflight"
)

const Name = "web"

// Provider is the web push driver: proxy mode for proxy-token devices, direct VAPID mode otherwise.
type Provider struct {
	log    *slog.Logger
	client *http.Client // admin-configured proxy
	direct *http.Client // client-supplied push endpoints

	keys    KeySource
	now     func() time.Time
	signers *lru.Cache[string, string]  // appID+public key -> base64url private key
	failed  *lru.Cache[string, failure] // appID -> recent key failure
	flight  singleflight.Group
}

type failure struct {
	at  time.Time
	err error
}

func NewProvider(log *slog.Logger) *Provider {
	signers, _ := lru.New[string, string](keyCache)
	failed, _ := lru.New[string, failure](keyCache)

	return &Provider{
		log:     log.With("component", "push.web"),
		client:  newClient(nil),
		direct:  newClient(nil),
		now:     time.Now,
		signers: signers,
		failed:  failed,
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
