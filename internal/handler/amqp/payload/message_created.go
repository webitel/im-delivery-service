package payload

import (
	"encoding/json"
	"maps"
	"strconv"

	"github.com/webitel/im-delivery-service/internal/domain/model"
	"github.com/webitel/im-delivery-service/internal/domain/util"
	"github.com/webitel/im-delivery-service/internal/service/markdown"
)

// Peer represents the sender's data in the incoming payload.
type Peer struct {
	ContactID string `json:"contact_id"`
	MemberID  string `json:"member_id"`
	Role      int    `json:"role"`
	Type      int    `json:"type"`
	IsBot     bool   `json:"is_bot"`
}

// Recipient represents a target participant in the conversation.
type Recipient struct {
	MemberID  string `json:"member_id"`
	ContactID string `json:"contact_id"`
	Role      int    `json:"role"`
	IsBot     bool   `json:"is_bot"`
}

// MessageCreatedV1 is the top-level structure for the version 1 message event.
type MessageCreatedV1 struct {
	MessageID   string          `json:"message_id"`
	ThreadID    string          `json:"thread_id"`
	DomainID    int32           `json:"domain_id"`
	From        Peer            `json:"from"`
	To          []Recipient     `json:"to"`
	Body        string          `json:"body"`
	Type        string          `json:"type"`
	OccurredAt  string          `json:"occurred_at"`
	SendID      string          `json:"send_id"`
	Images      []Image         `json:"images"`
	Documents   []Document      `json:"documents"`
	Interactive json.RawMessage `json:"interactive,omitempty"`
	Location    *Location       `json:"location,omitempty"`
	Contact     *Contact        `json:"contact,omitempty"`
	Metadata    map[string]any  `json:"metadata,omitempty"`
	System      *System         `json:"system,omitempty"`
	ReplyTo     *ReplyTo        `json:"reply_to,omitempty"`

	ForwardOrigin *ForwardOrigin `json:"forward_origin,omitempty"`

	// BotControllerMemberID is the member_id of the bot currently at the top of the
	// thread's control stack (the active controller). When set, a customer message must
	// reach only this bot among the bot participants — any other bot (e.g. the owner bot
	// suspended lower in the stack) must NOT be triggered.
	BotControllerMemberID *string `json:"bot_controller_member_id,omitempty"`

	Seq            int64  `json:"seq"`
	UpdatesCursor  string `json:"updates_cursor"`
	ConversationID string `json:"conversation_id,omitempty"`
}

type ForwardOrigin struct {
	Kind            int16   `json:"kind"`
	SenderID        *string `json:"sender_id,omitempty"`
	SenderName      string  `json:"sender_name,omitempty"`
	OriginalSentAt  int64   `json:"original_sent_at,omitempty"`
	SourceMessageID *string `json:"source_message_id,omitempty"`
}

func (forwardOrigin *ForwardOrigin) AsModel() *model.ForwardOrigin {
	if forwardOrigin == nil {
		return nil
	}

	out := &model.ForwardOrigin{
		Kind:           model.ForwardOriginKind(forwardOrigin.Kind),
		SenderName:     forwardOrigin.SenderName,
		OriginalSentAt: forwardOrigin.OriginalSentAt,
	}

	if forwardOrigin.SenderID != nil {
		id := util.SafeParseUUID(*forwardOrigin.SenderID)
		out.SenderID = &id
	}

	if forwardOrigin.SourceMessageID != nil {
		id := util.SafeParseUUID(*forwardOrigin.SourceMessageID)
		out.SourceMessageID = &id
	}

	return out
}

type ReplyTo struct {
	MessageID      string  `json:"message_id"`
	SenderID       string  `json:"sender_id"`
	Type           string  `json:"type"`
	Body           string  `json:"body"`
	CreatedAt      int64   `json:"created_at"`
	AttachmentKind *string `json:"attachment_kind,omitempty"`
	AttachmentName *string `json:"attachment_name,omitempty"`
	AttachmentMime *string `json:"attachment_mime,omitempty"`

	AttachmentAddress *string `json:"attachment_address,omitempty"`
	IsDeleted         bool    `json:"is_deleted,omitempty"`
}

func (replyTo *ReplyTo) AsModel() *model.ReplyTo {
	if replyTo == nil {
		return nil
	}

	return &model.ReplyTo{
		MessageID:      util.SafeParseUUID(replyTo.MessageID),
		SenderID:       util.SafeParseUUID(replyTo.SenderID),
		Type:           replyTo.Type,
		Body:           replyTo.Body,
		CreatedAt:      replyTo.CreatedAt,
		AttachmentKind: replyTo.AttachmentKind,
		AttachmentName: replyTo.AttachmentName,
		AttachmentMime: replyTo.AttachmentMime,

		AttachmentAddress: replyTo.AttachmentAddress,
		IsDeleted:         replyTo.IsDeleted,
	}
}

// ToDomain converts the AMQP payload into the internal domain model.
func (d *MessageCreatedV1) ToDomain() *model.Message {
	// Map the basic message structure and sender info.
	msg := &model.Message{
		ID:        util.SafeParseUUID(d.MessageID),
		SendID:    d.SendID,
		ThreadID:  util.SafeParseUUID(d.ThreadID),
		DomainID:  int64(d.DomainID),
		Text:      markdown.Render(d.Body, d.entities()),
		CreatedAt: util.SafeParseRFC3339(d.OccurredAt),
		Images:    d.mapImages(),
		Documents: d.mapDocs(),
		Metadata:  d.Metadata,
		Type:      d.Type,

		Seq:            d.Seq,
		UpdatesCursor:  d.UpdatesCursor,
		ConversationID: d.ConversationID,
		// Populate the sender with provided contact/member details.
		From: model.Peer{
			ID:       util.SafeParseUUID(d.From.ContactID),
			MemberID: d.From.MemberID,
			Role:     int32(d.From.Role),
		},
		Interactive:   d.Interactive,
		Location:      d.Location.AsModel(),
		Contact:       d.Contact.AsModel(),
		System:        d.System.AsModel(),
		ReplyTo:       d.ReplyTo.AsModel(),
		ForwardOrigin: d.ForwardOrigin.AsModel(),
	}

	// Map all recipients into the domain model.
	msg.To = make([]model.Peer, 0, len(d.To))
	for _, r := range d.To {
		msg.To = append(msg.To, model.Peer{
			ID:       util.SafeParseUUID(r.ContactID),
			MemberID: r.MemberID,
			Role:     int32(r.Role),
		})
	}

	return msg
}

// entities extracts and decodes the `entities` array nested inside d.Metadata, as
// populated by im-thread-service (mirrors shared.Entity's JSON shape there: {type,
// offset, length, value} with value=="" -- not null/omitted -- when unused). Returns
// nil (zero entities) if the key is missing or malformed; markdown.Render treats a
// nil/empty entities slice as a valid plain-text-only message.
func (d *MessageCreatedV1) entities() []model.Entity {
	raw, ok := d.Metadata["entities"]
	if !ok {
		return nil
	}

	encoded, err := json.Marshal(raw)
	if err != nil {
		return nil
	}

	var wire []entityWire
	if err := json.Unmarshal(encoded, &wire); err != nil {
		return nil
	}

	out := make([]model.Entity, 0, len(wire))
	for _, w := range wire {
		e := model.Entity{
			Type:   model.EntityType(w.Type),
			Offset: int32(w.Offset),
			Length: int32(w.Length),
		}

		if w.Value != "" {
			v := w.Value
			e.Value = &v
		}

		out = append(out, e)
	}

	return out
}

// entityWire is the JSON wire shape of one formatting entity as sent by
// im-thread-service inside metadata.entities (see im-thread-service's
// internal/domain/shared.Entity struct: Type/Offset/Length/Value, json tags
// type/offset/length/value, Value a plain non-pointer string that is "" when unused).
type entityWire struct {
	Type   string `json:"type"`
	Offset int    `json:"offset"`
	Length int    `json:"length"`
	Value  string `json:"value"`
}

// mapImages converts payload image entries into domain model images.
func (d *MessageCreatedV1) mapImages() []*model.Image {
	res := make([]*model.Image, 0, len(d.Images))
	for _, img := range d.Images {
		res = append(res, &model.Image{
			ID:   strconv.FormatInt(img.FileID, 10),
			Name: img.Name,
			Mime: img.Mime,
			URL:  img.URL,
		})
	}

	return res
}

// mapDocs converts payload document entries into domain model documents.
func (d *MessageCreatedV1) mapDocs() []*model.Document {
	res := make([]*model.Document, 0, len(d.Documents))
	for _, doc := range d.Documents {
		res = append(res, &model.Document{
			ID:   strconv.FormatInt(doc.FileID, 10),
			Name: doc.Name,
			Mime: doc.Mime,
			Size: doc.Size,
			URL:  doc.URL,
		})
	}

	return res
}

type Image struct {
	FileID int64  `json:"file_id"`
	Mime   string `json:"mime"`
	Name   string `json:"name"`
	URL    string `json:"url"`
}

type Document struct {
	FileID int64  `json:"file_id"`
	Mime   string `json:"mime"`
	Name   string `json:"name"`
	Size   int64  `json:"size"`
	URL    string `json:"url"`
}

type Location struct {
	Latitude  float64 `json:"latitude"`
	Longitude float64 `json:"longitude"`
	Address   *string `json:"address,omitempty"`
	Name      *string `json:"name,omitempty"`
}

func (location *Location) AsModel() *model.Location {
	if location == nil {
		return nil
	}

	return &model.Location{
		Latitude:  location.Latitude,
		Longitude: location.Longitude,
		Address:   location.Address,
		Name:      location.Name,
	}
}

type Contact struct {
	Name  *string `json:"name,omitempty"`
	Phone *string `json:"phone,omitempty"`
	Email *string `json:"email,omitempty"`
}

func (contact *Contact) AsModel() *model.Contact {
	if contact == nil {
		return nil
	}

	return &model.Contact{
		Name:  contact.Name,
		Phone: contact.Phone,
		Email: contact.Email,
	}
}

type System struct {
	Type     string         `json:"type"`
	Metadata map[string]any `json:"metadata,omitempty"`
}

func (system *System) AsModel() *model.System {
	if system == nil {
		return nil
	}

	return &model.System{
		Type:     system.Type,
		Metadata: maps.Clone(system.Metadata),
	}
}
