package payload

import (
	"bytes"
	"encoding/json"
	"strconv"
	"time"

	"github.com/webitel/im-delivery-service/internal/domain/model"
	"github.com/webitel/im-delivery-service/internal/domain/util"
)

// ThreadMergedV1 is the im_thread.<absorbed_thread_id>.thread.merged.v1 event published by
// im-thread-service when an absorbed thread is merged into a survivor thread on identity linking.
type ThreadMergedV1 struct {
	SurvivorThreadID string `json:"survivor_thread_id"`
	AbsorbedThreadID string `json:"absorbed_thread_id"`
	DomainID         int64  `json:"domain_id"`
	// ContactID is the authenticated (target) contact that owned the absorbed thread.
	ContactID    string    `json:"contact_id"`
	Participants []string  `json:"participants,omitempty"`
	OccurredAt   Timestamp `json:"occurred_at"`
}

func (t *ThreadMergedV1) ToDomain() *model.ThreadMerged {
	return &model.ThreadMerged{
		SurvivorThreadID: util.SafeParseUUID(t.SurvivorThreadID),
		AbsorbedThreadID: util.SafeParseUUID(t.AbsorbedThreadID),
	}
}

// Timestamp accepts either an RFC3339 string or Unix milliseconds (number or numeric
// string) and keeps it as Unix milliseconds; 0 when absent or unparsable.
type Timestamp int64

func (ts *Timestamp) UnmarshalJSON(b []byte) error {
	b = bytes.TrimSpace(b)
	if len(b) == 0 || bytes.Equal(b, []byte("null")) {
		*ts = 0

		return nil
	}

	if b[0] == '"' {
		var s string
		if err := json.Unmarshal(b, &s); err != nil {
			return err
		}

		if ms, err := strconv.ParseInt(s, 10, 64); err == nil {
			*ts = Timestamp(ms)

			return nil
		}

		if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
			*ts = Timestamp(t.UnixMilli())

			return nil
		}

		*ts = 0

		return nil
	}

	ms, err := strconv.ParseInt(string(b), 10, 64)
	if err != nil {
		*ts = 0

		return nil //nolint:nilerr // A malformed timestamp must not drop the whole event.
	}

	*ts = Timestamp(ms)

	return nil
}
