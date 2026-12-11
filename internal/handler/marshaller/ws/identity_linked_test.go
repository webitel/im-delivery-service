package wsmarshaller

import (
	"encoding/json"
	"testing"

	"github.com/google/uuid"

	"github.com/webitel/im-delivery-service/internal/domain/event"
	"github.com/webitel/im-delivery-service/internal/domain/model"
)

func TestMarshal_IdentityLinkedAndThreadMerged(t *testing.T) {
	target := uuid.New()
	survivor := uuid.New()
	absorbed := uuid.New()

	cases := map[string]struct {
		ev   event.Eventer
		want string
	}{
		"identity_linked_event": {
			ev:   event.NewIdentityLinkedEvent(&model.IdentityLinked{TargetContactID: target}, uuid.New()),
			want: `{"target_contact_id":"` + target.String() + `"}`,
		},
		"thread_merged_event": {
			ev:   event.NewThreadMergedEvent(&model.ThreadMerged{SurvivorThreadID: survivor, AbsorbedThreadID: absorbed}, uuid.New(), 1, 0),
			want: `{"survivor_thread_id":"` + survivor.String() + `","absorbed_thread_id":"` + absorbed.String() + `"}`,
		},
	}

	for key, tc := range cases {
		t.Run(key, func(t *testing.T) {
			data, err := New().Marshal(tc.ev, model.Viewer{})
			if err != nil {
				t.Fatal(err)
			}

			var out struct {
				Payload map[string]json.RawMessage `json:"payload"`
			}
			if err := json.Unmarshal(data.([]byte), &out); err != nil {
				t.Fatal(err)
			}

			if got := string(out.Payload[key]); got != tc.want {
				t.Fatalf("payload[%s] = %s, want %s", key, got, tc.want)
			}
		})
	}
}
