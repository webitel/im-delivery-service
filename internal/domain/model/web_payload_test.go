package model

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/uuid"
)

func payloadMap(t *testing.T, req *PushRequest) map[string]any {
	t.Helper()

	raw, err := json.Marshal(NewWebPayload(req))
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	out := map[string]any{}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}

	return out
}

func baseRequest(meta map[string]string) *PushRequest {
	base := map[string]string{
		"chat.id":            "thread-1",
		"message.id":         "msg-1",
		"message.type":       "text",
		"message.text":       "hello",
		"message.created_at": "1734441600000",
		"sender.id":          "user-1",
		"sender_name":        "Ihor",
	}
	for k, v := range meta {
		base[k] = v
	}

	return &PushRequest{CollapseID: "event-1", Metadata: base}
}

// AC-S4-1
func TestNewWebPayloadText(t *testing.T) {
	got := payloadMap(t, baseRequest(nil))

	want := map[string]any{
		"event_id":   "event-1",
		"thread_id":  "thread-1",
		"message_id": "msg-1",
		"type":       "text",
		"text":       "hello",
		"sender":     map[string]any{"id": "user-1", "name": "Ihor"},
		"created_at": float64(1734441600000),
	}

	wantJSON, _ := json.Marshal(want)
	gotJSON, _ := json.Marshal(got)

	if string(wantJSON) != string(gotJSON) {
		t.Fatalf("payload = %s, want %s", gotJSON, wantJSON)
	}

	if _, ok := got["files"]; ok {
		t.Fatal("text message must not have files")
	}
}

// AC-S4-2
func TestNewWebPayloadTruncatesText(t *testing.T) {
	long := strings.Repeat("щ", 300)
	got := payloadMap(t, baseRequest(map[string]string{"message.text": long}))

	if got["text"] != strings.Repeat("щ", 256) {
		t.Fatalf("text has %d runes, want first 256", len([]rune(got["text"].(string))))
	}
}

// AC-S4-3
func TestNewWebPayloadFiles(t *testing.T) {
	name := strings.Repeat("ф", 120)

	for _, kind := range []string{"image", "document"} {
		t.Run(kind, func(t *testing.T) {
			got := payloadMap(t, baseRequest(map[string]string{
				"message.type": kind,
				"message.text": "",
				"file.name":    name,
				"file.count":   "3",
			}))

			if got["type"] != kind || got["text"] != "" {
				t.Fatalf("type/text = %v/%v", got["type"], got["text"])
			}

			files, ok := got["files"].(map[string]any)
			if !ok {
				t.Fatalf("files missing: %v", got)
			}

			if files["first"] != strings.Repeat("ф", 100) || files["count"] != float64(3) {
				t.Fatalf("files = %v", files)
			}
		})
	}
}

// AC-S4-4
func TestNewWebPayloadTypesWithoutFiles(t *testing.T) {
	for _, kind := range []string{"location", "contact", "interactive", "system", "brand_new"} {
		t.Run(kind, func(t *testing.T) {
			got := payloadMap(t, baseRequest(map[string]string{"message.type": kind}))

			if got["type"] != kind {
				t.Fatalf("type = %v, want %s as is", got["type"], kind)
			}

			if _, ok := got["files"]; ok {
				t.Fatalf("%s must not have files", kind)
			}
		})
	}
}

// AC-S4-5
func TestNewWebPayloadSenderName(t *testing.T) {
	got := payloadMap(t, baseRequest(map[string]string{"sender_name": "Operator Anna"}))

	sender := got["sender"].(map[string]any)
	if sender["name"] != "Operator Anna" || sender["id"] != "user-1" {
		t.Fatalf("sender = %v", sender)
	}
}

// AC-S4-6
func TestNewWebPayloadWithoutNewMetadata(t *testing.T) {
	req := &PushRequest{
		CollapseID: "event-1",
		Metadata: map[string]string{
			"sender_name": "Ihor",
			"text":        "hi",
			"chat.id":     "thread-1",
			"message.id":  "msg-1",
		},
	}

	got := payloadMap(t, req)

	if got["event_id"] != "event-1" || got["thread_id"] != "thread-1" || got["message_id"] != "msg-1" {
		t.Fatalf("ids lost: %v", got)
	}

	if got["type"] != "" || got["text"] != "" || got["created_at"] != float64(0) {
		t.Fatalf("missing fields must be empty/zero: %v", got)
	}

	if _, ok := got["files"]; ok {
		t.Fatal("files must be omitted")
	}
}

func TestNewWebPayloadNilMetadata(t *testing.T) {
	_ = NewWebPayload(&PushRequest{})
}

// The web senders build the payload from the request, so FillFromEvent must keep the metadata.
func TestFillFromEventKeepsMetadata(t *testing.T) {
	ev := fakeEvent{
		id:   uuid.NewString(),
		uid:  uuid.New(),
		kind: "MessageCreated",
		meta: map[string]string{"message.type": "text", "chat.id": "c"},
	}

	var req PushRequest
	req.FillFromEvent(ev)

	if req.Metadata["message.type"] != "text" || req.Metadata["chat.id"] != "c" {
		t.Fatalf("metadata = %v", req.Metadata)
	}
}
