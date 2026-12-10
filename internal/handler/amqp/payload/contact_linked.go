package payload

// ContactLinkedUpdate is the updates.contact.linked.<dc> event (auth.v1 UpdateContactLinked,
// protojson with proto names) published by im-account-service on im_system.events when a
// guest contact (source) is linked to an authenticated contact (target).
type ContactLinkedUpdate struct {
	// Source is the guest Authorization (session) that was revoked; Source.Contact is the guest contact.
	Source *AuthPayload `json:"source"`
	// Target is the authenticated (JWT) contact the guest was linked to.
	Target *ContactPayload `json:"target"`
}
