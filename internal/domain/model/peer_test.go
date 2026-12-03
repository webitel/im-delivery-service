package model

import "testing"

func TestPeerDisplayNameFor(t *testing.T) {
	operator := Peer{Issuer: IssuerWebitel, Name: "Ivan Petrenko", ChatName: "Support"}
	operatorNoChat := Peer{Issuer: IssuerWebitel, Name: "Ivan Petrenko"}
	client := Peer{Issuer: "portal", Name: "Client", ChatName: "X"}

	tests := []struct {
		name      string
		peer      Peer
		viewerIss string
		want      string
	}{
		{"operator to internal reader", operator, IssuerWebitel, "Ivan Petrenko"},
		{"operator to external reader", operator, "portal", "Support"},
		{"operator to reader without issuer", operator, "", "Support"},
		{"operator without chat name to external reader", operatorNoChat, "portal", "Ivan Petrenko"},
		{"non-operator to external reader", client, "portal", "Client"},
		{"non-operator to internal reader", client, IssuerWebitel, "Client"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.peer.DisplayNameFor(tt.viewerIss); got != tt.want {
				t.Errorf("DisplayNameFor(%q) = %q, want %q", tt.viewerIss, got, tt.want)
			}
		})
	}
}

func TestIsExternalViewer(t *testing.T) {
	if IsExternalViewer(IssuerWebitel) {
		t.Errorf("webitel reader must be internal")
	}

	for _, iss := range []string{"portal", "", "Webitel"} {
		if !IsExternalViewer(iss) {
			t.Errorf("reader %q must be external", iss)
		}
	}
}

func TestPeerViewFor(t *testing.T) {
	operator := Peer{Issuer: IssuerWebitel, Name: "Ivan Petrenko", Username: "ivan.p", ChatName: "Support"}

	ext := operator.ViewFor("portal")
	if ext.Name != "Support" || ext.Username != "Support" || ext.ChatName != "" {
		t.Errorf("external view = %+v, want name/username Support and no chat name", ext)
	}

	in := operator.ViewFor(IssuerWebitel)
	if in.Name != "Ivan Petrenko" || in.Username != "ivan.p" || in.ChatName != "" {
		t.Errorf("internal view = %+v, want real name/username and no chat name", in)
	}

	noChat := Peer{Issuer: IssuerWebitel, Name: "Ivan Petrenko", Username: "ivan.p"}.ViewFor("portal")
	if noChat.Name != "Ivan Petrenko" || noChat.Username != "ivan.p" {
		t.Errorf("operator without chat name must keep real identity, got %+v", noChat)
	}

	client := Peer{Issuer: "portal", Name: "Client", Username: "client", ChatName: "X"}.ViewFor("portal")
	if client.Name != "Client" || client.Username != "client" || client.ChatName != "" {
		t.Errorf("non-operator view = %+v", client)
	}

	if operator.ChatName != "Support" || operator.Name != "Ivan Petrenko" {
		t.Errorf("ViewFor must not mutate the receiver")
	}
}
