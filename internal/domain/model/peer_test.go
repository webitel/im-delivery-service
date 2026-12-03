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
