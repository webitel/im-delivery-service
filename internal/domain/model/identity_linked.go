package model

import "github.com/google/uuid"

// IdentityLinked tells a guest (source) contact's connections that the contact was
// linked to an authenticated (JWT) contact. The guest session is revoked, so the
// server closes every connection of the source right after delivering it; the client
// should reconnect as the target contact.
type IdentityLinked struct {
	TargetContactID uuid.UUID `json:"target_contact_id"`
}

// ThreadMerged tells a thread participant that the absorbed thread was merged into
// the survivor thread, so the UI can switch its window to the survivor.
type ThreadMerged struct {
	SurvivorThreadID uuid.UUID `json:"survivor_thread_id"`
	AbsorbedThreadID uuid.UUID `json:"absorbed_thread_id"`
}

// [CLOSE] Disconnect reasons and WebSocket close code for identity linking.
const (
	// StatusIdentityLinked is the Disconnected status/reason sent when a guest contact was linked.
	StatusIdentityLinked = "IDENTITY_LINKED"
	// CloseCodeIdentityLinked is the WebSocket close code (private range 4000-4999).
	CloseCodeIdentityLinked = 4001
)
