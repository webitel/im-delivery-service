package model

import (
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

// ParsePeerType maps a contact's channel type onto the addressing kind. Every
// unrecognised type addresses a user: PeerType has no zero member, and an unset
// one leaves a gRPC Peer without any Kind.
func ParsePeerType(t string) PeerType {
	switch t {
	case "group":
		return PeerGroup
	case "channel":
		return PeerChannel
	default:
		return PeerUser
	}
}

type Peer struct {
	ID          uuid.UUID `json:"id"`
	Type        PeerType  `json:"type"`
	ContactType string    `json:"-"`
	Sub         string    `json:"sub,omitempty"`
	Issuer      string    `json:"issuer,omitempty"`
	Name        string    `json:"name,omitempty"`
	Username    string    `json:"username,omitempty"`
	// ChatName is the operator's chat display name shown to external readers
	// (contact-service chat_display_name); empty when unset.
	ChatName string `json:"chat_name,omitempty"`
	IsBot    bool   `json:"is_bot"`
	MemberID string `json:"member_id,omitempty"`
	Role     int32  `json:"role,omitempty"`
	DomainID int    `json:"domain_id,omitempty"`
}

// IssuerWebitel is the issuer of Webitel's own users (operators) and of internal readers.
const IssuerWebitel = "webitel"

// IsExternalViewer reports whether a reader authenticated by issuer iss is outside Webitel.
func IsExternalViewer(iss string) bool { return iss != IssuerWebitel }

// Viewer is the reader an event is rendered for: its contact id (per-viewer
// fields such as a reaction's reacted_by_me) and its issuer (which name of an
// operator it may see). The zero Viewer is an external reader with no id.
type Viewer struct {
	ContactID uuid.UUID
	Iss       string
}

// DisplayNameFor returns the name under which p must be shown to a reader with issuer viewerIss:
// an operator (Issuer == IssuerWebitel) is shown to external readers by chat name when set,
// everyone else (and every internal reader) sees the real name.
// [RULE] This is the only place that decides which name a reader sees.
func (p Peer) DisplayNameFor(viewerIss string) string {
	if p.showsChatNameTo(viewerIss) {
		return p.ChatName
	}

	return p.Name
}

// ViewFor returns a copy of p as a reader with issuer viewerIss must see it. When the
// chat name applies it replaces both the name and the username, so the operator's real
// identity does not leak through the login. ChatName itself never leaves the service raw.
func (p Peer) ViewFor(viewerIss string) Peer {
	if p.showsChatNameTo(viewerIss) {
		p.Name = p.ChatName
		p.Username = p.ChatName
	}

	p.ChatName = ""

	return p
}

func (p Peer) showsChatNameTo(viewerIss string) bool {
	return p.ChatName != "" && p.Issuer == IssuerWebitel && IsExternalViewer(viewerIss)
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

// CopyMembership returns enriched with the thread membership (member id and
// role) of p, which contact enrichment does not know about. Bot-ness is
// per-membership, so a known membership also overrides the contact's is_bot.
func (p Peer) CopyMembership(enriched Peer) Peer {
	enriched.MemberID = p.MemberID
	enriched.Role = p.Role

	if p.MemberID != "" {
		enriched.IsBot = p.IsBot
	}

	return enriched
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
