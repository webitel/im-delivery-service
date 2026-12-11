package payload

import (
	"encoding/json"
	"testing"
)

// im-thread-service puts the edited message's per-thread seq on the edited
// event; it must reach the domain model, and an old event without it decodes as 0.
func TestMessageEditedV1_ToDomain_Seq(t *testing.T) {
	tests := []struct {
		name string
		raw  string
		want int64
	}{
		{"seq set", `{"seq":7,"version":2}`, 7},
		{"event from a producer without seq", `{"version":2}`, 0},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var in MessageEditedV1
			if err := json.Unmarshal([]byte(tt.raw), &in); err != nil {
				t.Fatal(err)
			}

			if got := in.ToDomain().Seq; got != tt.want {
				t.Fatalf("seq = %d, want %d", got, tt.want)
			}
		})
	}
}
