package model

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestParseVoipUserID(t *testing.T) {
	want := uuid.MustParse("00010203-0405-0607-0809-0a0b0c0d0e0f")

	for _, tc := range []struct {
		in string
		ok bool
	}{
		{"AAECAwQFBgcICQoLDA0ODw", true},               // AOR: base64url, 22 chars
		{" AAECAwQFBgcICQoLDA0ODw ", true},             // trimmed
		{"00010203-0405-0607-0809-0a0b0c0d0e0f", true}, // UUID
		{"AAAAAAAAAAAAAAAAAAAAAA", false},              // uuid.Nil
		{"AAECAwQFBgcICQoLDA0OD", false},               // 21 chars
		{"1001", false},                                // extension
		{"", false},
	} {
		got, ok := ParseVoipUserID(tc.in)
		if ok != tc.ok || (ok && got != want) {
			t.Errorf("ParseVoipUserID(%q) = %v, %v ; want ok=%v", tc.in, got, ok, tc.ok)
		}
	}
}

func TestVoipCallValidate(t *testing.T) {
	valid := func() VoipCall {
		return VoipCall{Dc: 1, CallId: uuid.NewString(), To: VoipPeer{ContactID: uuid.New()}, Timeout: 30 * time.Second}
	}

	for name, tc := range map[string]struct {
		mod func(*VoipCall)
		ok  bool
	}{
		"valid":            {func(*VoipCall) {}, true},
		"session":          {func(c *VoipCall) { c.To = VoipPeer{SessionID: uuid.NewString()} }, true},
		"contact via app":  {func(c *VoipCall) { c.To.AppID = uuid.NewString() }, true},
		"no dc":            {func(c *VoipCall) { c.Dc = 0 }, false},
		"no call_id":       {func(c *VoipCall) { c.CallId = "" }, false},
		"call_id not uuid": {func(c *VoipCall) { c.CallId = "abc" }, false},
		"no timeout":       {func(c *VoipCall) { c.Timeout = 0 }, false},
		"no to":            {func(c *VoipCall) { c.To = VoipPeer{} }, false},
		"bad session":      {func(c *VoipCall) { c.To = VoipPeer{SessionID: "x"} }, false},
		"bad app":          {func(c *VoipCall) { c.To.AppID = "x" }, false},
	} {
		c := valid()
		tc.mod(&c)

		if err := c.Validate(); (err == nil) != tc.ok {
			t.Errorf("%s: err=%v ; want ok=%v", name, err, tc.ok)
		}
	}
}

func TestVoipCancelValidate(t *testing.T) {
	c := VoipCancel{Dc: 1, CallId: uuid.NewString(), To: VoipPeer{ContactID: uuid.New()}, Reason: VoipCancelMissed}
	if err := c.Validate(); err != nil {
		t.Error(err)
	}

	c.Reason = "BOGUS"
	if err := c.Validate(); err == nil {
		t.Error("invalid reason: want error")
	}
}

func TestVoipCallMaxTimeout(t *testing.T) {
	c := &VoipCall{Dc: 1, CallId: "b142d050-d8cc-441f-be7e-d673570d6729", To: VoipPeer{ContactID: uuid.New()}, Timeout: VoipMaxTimeout + time.Second}
	if err := c.Validate(); err == nil {
		t.Error("want error: over the max timeout")
	}

	c.Timeout = VoipMaxTimeout
	if err := c.Validate(); err != nil {
		t.Errorf("max timeout: %v", err)
	}
}

func TestVoipCallerIDClamp(t *testing.T) {
	c := VoipCallerID{ID: strings.Repeat("x", 37), Name: strings.Repeat("я", VoipMaxNameLen+10)}
	c.Clamp()

	if c.ID != "" || len([]rune(c.Name)) != VoipMaxNameLen || c.Name != strings.Repeat("я", VoipMaxNameLen) {
		t.Errorf("%q, %d runes ; want ID dropped, name truncated (runes)", c.ID, len([]rune(c.Name)))
	}

	ok := VoipCallerID{ID: "b142d050-d8cc-441f-be7e-d673570d6729", Name: "Alice"}

	c = ok
	if c.Clamp(); c != ok {
		t.Errorf("%+v ; want unchanged", c)
	}
}

func TestVoipClientError(t *testing.T) {
	for name, tc := range map[string]struct {
		err       error
		permanent bool
	}{
		"no key":   {errors.New("missing p8 key"), true},
		"timeout":  {fmt.Errorf("creds: %w", context.DeadlineExceeded), false},
		"canceled": {context.Canceled, false},
		"network":  {&net.OpError{Op: "dial", Err: errors.New("connection refused")}, false},
	} {
		err := VoipClientError("fcm", tc.err)
		if VoipPermanent(err) != tc.permanent || errors.Is(err, ErrVoipConfig) != tc.permanent {
			t.Errorf("%s: %v ; want permanent (config)=%v", name, err, tc.permanent)
		}

		if !errors.Is(err, tc.err) {
			t.Errorf("%s: %v ; want the cause wrapped", name, err)
		}
	}
}
