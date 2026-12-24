package web

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestCheckPublic(t *testing.T) {
	for _, addr := range []string{
		"127.0.0.1:443", "10.0.0.1:443", "192.168.1.1:443", "172.16.0.1:443",
		"169.254.169.254:443", "0.0.0.0:443", "100.64.0.1:443", "224.0.0.1:443",
		"[::1]:443", "[fc00::1]:443", "[fe80::1]:443", "[::ffff:127.0.0.1]:443",
	} {
		if checkPublic(addr) == nil {
			t.Errorf("%s must be refused", addr)
		}
	}

	for _, addr := range []string{"8.8.8.8:443", "[2606:4700::1111]:443"} {
		if err := checkPublic(addr); err != nil {
			t.Errorf("%s must be allowed: %v", addr, err)
		}
	}
}

func TestPublicOnlyRefusesLoopback(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer srv.Close()

	prov := NewProvider(logger(&bytes.Buffer{})).WithPublicOnly()

	resp, err := prov.direct.Get(srv.URL)
	if err == nil {
		resp.Body.Close()
		t.Fatal("loopback dial must be refused")
	}
}

func TestRedirectNotFollowed(t *testing.T) {
	hits := 0

	target := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits++ }))
	defer target.Close()

	srv := httptest.NewServer(http.RedirectHandler(target.URL, http.StatusFound))
	defer srv.Close()

	prov := NewProvider(logger(&bytes.Buffer{}))
	for _, client := range []*http.Client{prov.client, prov.direct} {
		resp, err := client.Get(srv.URL)
		if err != nil {
			t.Fatal(err)
		}

		resp.Body.Close()

		if resp.StatusCode != http.StatusFound || hits != 0 {
			t.Fatalf("redirect followed: status %d hits %d", resp.StatusCode, hits)
		}
	}
}
