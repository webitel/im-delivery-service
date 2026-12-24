package model

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
)

// [VOIP] Incoming call VoIP PUSH: wakes up the IM end-User device(s), so they can
// (re-)REGISTER to the SIP proxy (OpenSIPS) and receive the call (INVITE).
// See voip.v1.Location (PushOriginate, PushCancel) and the OpenSIPS E_IM_PUSH_* events.

// VoipCancelReason is why the incoming call is over ; drives the device UI.
// Values are the voip.v1.CancelReason names: the OpenSIPS event [reason] as is.
type VoipCancelReason string

const (
	VoipCancelUnspecified       VoipCancelReason = "CANCEL_UNSPECIFIED"        // dismiss
	VoipCancelMissed            VoipCancelReason = "CANCEL_MISSED"             // caller hang up, ring timeout ; "Missed call"
	VoipCancelAnsweredElsewhere VoipCancelReason = "CANCEL_ANSWERED_ELSEWHERE" // dismiss silently
	VoipCancelDeclinedElsewhere VoipCancelReason = "CANCEL_DECLINED_ELSEWHERE" // dismiss silently
)

// Missed reports whether the device shows the "Missed call" notification.
func (r VoipCancelReason) Missed() bool { return r == VoipCancelMissed }

// VoipPeer is the callee: the IM end-User device(s) ; exactly one of:
//   - [ContactID]          : all the VoIP PUSH devices of the Contact ;
//   - [ContactID] + [AppID]: the devices signed-in VIA the App only ;
//   - [SessionID]          : the device (session) only.
type VoipPeer struct {
	SessionID string
	ContactID uuid.UUID
	AppID     string
}

func (p VoipPeer) Validate() error {
	switch {
	case p.SessionID != "":
		if _, err := uuid.Parse(p.SessionID); err != nil {
			return fmt.Errorf("to.session_id: invalid %q", p.SessionID)
		}

		return nil
	case p.ContactID != uuid.Nil:
		if p.AppID != "" {
			if _, err := uuid.Parse(p.AppID); err != nil {
				return fmt.Errorf("to.user.app: invalid %q", p.AppID)
			}
		}

		return nil
	}

	return errors.New("to: required")
}

func (p VoipPeer) String() string {
	switch {
	case p.SessionID != "":
		return "session:" + p.SessionID
	case p.AppID != "":
		return "contact:" + p.ContactID.String() + "@app:" + p.AppID
	}

	return "contact:" + p.ContactID.String()
}

// VoipCallerID is the caller to display ; NOT authorized, NOT resolved.
type VoipCallerID struct {
	// IM Contact of the caller: UUID -or- AOR base64url(UUID) ; empty - NOT an IM Contact.
	ID string
	// Display name, as is ; see Clamp.
	Name string
}

const (
	// VoipMaxNameLen : the caller display name limit, runes ; the PUSH size (APNs / FCM ~4KB).
	VoipMaxNameLen = 128
	// voipMaxCallerIDLen : the UUID (36) ; longer - NOT an IM Contact (e.g. the SIP From user).
	voipMaxCallerIDLen = 36
)

// Clamp the caller fields to the PUSH payload limits: the name truncated ;
// the too long [ID] dropped: NOT an IM Contact anyway.
func (c *VoipCallerID) Clamp() {
	if len(c.ID) > voipMaxCallerIDLen {
		c.ID = ""
	}

	if r := []rune(c.Name); len(r) > VoipMaxNameLen {
		c.Name = string(r[:VoipMaxNameLen])
	}
}

// VoipCall is the VoIP PUSH (call) request: wake up the callee device(s).
type VoipCall struct {
	Dc   int64
	To   VoipPeer
	From VoipCallerID

	CallId    string        // UUID ; idempotency key ; CallKit UUID ; SIP X-Webitel-Uuid
	Timeout   time.Duration // Ring timeout ; the PUSH TTL ; [ExpiresAt] = now + [Timeout].
	ExpiresAt time.Time
	Video     bool

	Var map[string]string
}

func (c *VoipCall) Validate() error {
	if c.Dc <= 0 {
		return errors.New("dc: required")
	}

	if err := validateCallID(c.CallId); err != nil {
		return err
	}

	if c.Timeout <= 0 {
		return errors.New("timeout: required")
	}

	if c.Timeout > VoipMaxTimeout {
		return fmt.Errorf("timeout: %s ; max %s", c.Timeout, VoipMaxTimeout)
	}

	return c.To.Validate()
}

// VoipMaxTimeout : the ring timeout limit ; the call is over by then (the cancel marks
// outlive it: the late originate MUST NOT ring).
const VoipMaxTimeout = 5 * time.Minute

// VoipCancel is the PUSH (cancel) request: the incoming call is over.
type VoipCancel struct {
	Dc int64
	To VoipPeer

	CallId string
	Reason VoipCancelReason
	// Device (session) answered / declined ; skipped ; OPTIONAL.
	ExceptSessionID string
}

func (c *VoipCancel) Validate() error {
	if c.Dc <= 0 {
		return errors.New("dc: required")
	}

	if err := validateCallID(c.CallId); err != nil {
		return err
	}

	switch c.Reason {
	case VoipCancelUnspecified, VoipCancelMissed, VoipCancelAnsweredElsewhere, VoipCancelDeclinedElsewhere:
	default:
		return fmt.Errorf("reason: invalid %q", c.Reason)
	}

	return c.To.Validate()
}

func validateCallID(callID string) error {
	if callID == "" {
		return errors.New("call_id: required")
	}

	if _, err := uuid.Parse(callID); err != nil {
		return fmt.Errorf("call_id: invalid UUID %q", callID)
	}

	return nil
}

// VoipDevice is the IM end-User device (session) that can be woken up by the VoIP PUSH.
type VoipDevice struct {
	SessionID string // authorization.(session).id
	Name      string // authorization.(session).name
	AppID     string
	Platform  string // android, ios
	PushType  string // fcm, apn
	// VoIP PUSH token: APNs PushKit -or- FCM ; the call.
	VoipToken string
	// Regular PUSH token, if registered: the cancel (iOS: NOT PushKit) ; OPTIONAL.
	PushToken  string
	PushConfig PushConfig
}

// VoipPushResult is the PUSH result for a single device.
type VoipPushResult struct {
	// MessageID : the PUSH provider message ID, if any ; to debug / trace the delivery:
	// APNs apns-id (on failure as well) ; FCM message name (on success only).
	MessageID   string
	SessionID   string
	SessionName string
	// nil - accepted by the PUSH provider (APNs / FCM).
	Err error
}

// ErrVoipTokenInvalid : the PUSH provider rejected the device token as no longer
// valid (APNs 410 Unregistered / BadDeviceToken ; FCM UNREGISTERED / INVALID_ARGUMENT).
var ErrVoipTokenInvalid = errors.New("voip: device token invalid")

// ErrVoipNoToken : the device has no token for the PUSH kind requested.
var ErrVoipNoToken = errors.New("voip: device has no PUSH token")

// ErrVoipConfig : the App PUSH configuration is broken (credentials, topic ; e.g. APNs 403
// InvalidProviderToken, BadTopic ; FCM UNAUTHENTICATED) ; NOT retried: permanent ;
// counted against the App breaker.
var ErrVoipConfig = errors.New("voip: App PUSH config rejected")

// ErrVoipRejected : the PUSH request is rejected (e.g. APNs 413 PayloadTooLarge ; FCM
// INVALID_ARGUMENT) ; NOT retried: permanent ; NOT the provider failure (breaker).
var ErrVoipRejected = errors.New("voip: PUSH rejected")

// VoipClientError classifies the PUSH [provider] client setup (resolve) failure: the timeout,
// cancel, network error - transient ; otherwise ErrVoipConfig (credentials, proxy URL, ...).
func VoipClientError(provider string, err error) error {
	var netErr net.Error
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) || errors.As(err, &netErr) {
		return fmt.Errorf("%s: client: %w", provider, err)
	}

	return fmt.Errorf("%w: %s: client: %w", ErrVoipConfig, provider, err)
}

// VoipPermanent : the PUSH failure NOT to be retried: the same request fails again.
func VoipPermanent(err error) bool {
	return errors.Is(err, ErrVoipTokenInvalid) || errors.Is(err, ErrVoipNoToken) ||
		errors.Is(err, ErrVoipConfig) || errors.Is(err, ErrVoipRejected)
}

// ParseVoipUserID decodes the IM Contact id given as the SIP AOR user
// base64url(uuid), no padding, 22 chars -or- as the UUID itself.
// The copy of im-account-service model.ParseVoipUserId (internal there).
func ParseVoipUserID(user string) (uuid.UUID, bool) {
	user = strings.TrimSpace(user)
	if len(user) == base64.RawURLEncoding.EncodedLen(16) { // 22
		if data, err := base64.RawURLEncoding.DecodeString(user); err == nil {
			id, err := uuid.FromBytes(data)

			return id, err == nil && id != uuid.Nil
		}
	}

	id, err := uuid.Parse(user)

	return id, err == nil && id != uuid.Nil
}

// [PAYLOAD] The VoIP PUSH data ; flat string keys: the same for APNs (custom keys) and FCM (data).
// TODO: agree with the mobile team (see docs/voip-push-plan.md, 5.5).
const (
	VoipPushTypeCall   = "voip_call"
	VoipPushTypeCancel = "voip_cancel"
)

// PushData is the call PUSH payload ; [Var] never overrides the reserved keys.
func (c *VoipCall) PushData() map[string]string {
	data := make(map[string]string, len(c.Var)+8)
	for k, v := range c.Var {
		data[k] = v
	}

	data["type"] = VoipPushTypeCall
	data["call_id"] = c.CallId
	// [to] the IM Contact called (UUID) ; the app checks it is its own account ; empty - the session given
	data["to"] = ""
	if c.To.ContactID != uuid.Nil {
		data["to"] = c.To.ContactID.String()
	}
	data["from.id"] = c.From.ID
	data["from.name"] = c.From.Name
	data["video"] = "0"
	if c.Video {
		data["video"] = "1"
	}
	// [expires_at] unix ms ; the late delivered PUSH is dropped by the device
	data["expires_at"] = strconv.FormatInt(c.ExpiresAt.UnixMilli(), 10)

	return data
}

// PushData is the cancel PUSH payload.
func (c *VoipCancel) PushData() map[string]string {
	return map[string]string{
		"type":    VoipPushTypeCancel,
		"call_id": c.CallId,
		"reason":  string(c.Reason),
	}
}
