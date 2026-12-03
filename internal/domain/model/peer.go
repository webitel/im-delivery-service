package model

import (
	"cmp"
	"strings"

	"github.com/google/uuid"
)

//go:generate stringer -type=PeerType
type PeerType int16

const (
	PeerUser PeerType = iota + 1
	PeerGroup
	PeerChannel
)

type Peer struct {
	ID          uuid.UUID `json:"id"`
	Type        PeerType  `json:"type"`
	ContactType string    `json:"-"`
	Sub         string    `json:"sub,omitempty"`
	Issuer      string    `json:"issuer,omitempty"`
	Name        string    `json:"name,omitempty"`
	// ChatName is the operator's chat display name shown to external readers
	// (contact-service chat_display_name); empty when unset.
	ChatName string `json:"chat_name,omitempty"`
	IsBot       bool      `json:"is_bot"`
	MemberID    string    `json:"member_id,omitempty"`
	Role        int32     `json:"role,omitempty"`
	DomainID    int       `json:"domain_id,omitempty"`
}

// IssuerWebitel is the issuer of Webitel's own users (operators) and of internal readers.
const IssuerWebitel = "webitel"

// IsExternalViewer reports whether a reader authenticated by issuer iss is outside Webitel.
func IsExternalViewer(iss string) bool { return iss != IssuerWebitel }

// DisplayNameFor returns the name under which p must be shown to a reader with issuer viewerIss:
// an operator (Issuer == IssuerWebitel) is shown to external readers by chat name when set,
// everyone else (and every internal reader) sees the real name.
// [RULE] This is the only place that decides which name a reader sees.
func (p Peer) DisplayNameFor(viewerIss string) string {
	if p.Issuer == IssuerWebitel && IsExternalViewer(viewerIss) {
		return cmp.Or(p.ChatName, p.Name)
	}

	return p.Name
}

type PeerOption func(*Peer)

// WithIdentity applies enrichment data from external services.
func WithIdentity(sub, issuer, name string) PeerOption {
	return func(p *Peer) {
		p.Sub = sub
		p.Issuer = issuer
		p.Name = name
	}
}

// [OPTION] WithBot sets the bot status for the peer.
func WithBot(isBot bool) PeerOption {
	return func(p *Peer) {
		p.IsBot = isBot
	}
}

func WithDomainID(domainID int) PeerOption { return func(p *Peer) { p.DomainID = domainID } }

func NewPeer(id uuid.UUID, pType PeerType, opts ...PeerOption) Peer {
	p := Peer{ID: id, Type: pType}
	for _, opt := range opts {
		opt(&p)
	}

	return p
}

// IsEnriched determines if the peer has verified identity metadata.
func (p Peer) IsEnriched() bool {
	return p.Sub != ""
}

// GetRoutingParts returns normalized segments for RabbitMQ routing keys.
func (p Peer) GetRoutingParts() (sub, issuer string) {
	sub, issuer = "any", "any"
	// [NORMALIZATION] Ensure consistent casing for routing logic.
	if p.Sub != "" {
		sub = strings.ToLower(p.Sub)
	}

	if p.Issuer != "" {
		issuer = strings.ToLower(p.Issuer)
	}

	return sub, issuer
}
