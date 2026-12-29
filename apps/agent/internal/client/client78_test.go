package client

// Audit #78: non-loopback cleartext panel URLs are refused.

import (
	"context"
	"strings"
	"testing"
)

func TestValidatePanelURL(t *testing.T) {
	good := []string{
		"https://zone.omeluvo.online",
		"https://panel.example.com:8443",
		"wss://panel.example.com",
		"http://localhost:8080",
		"http://127.0.0.1:8080",
		"http://[::1]:8080",
		"ws://localhost:8080",
	}
	for _, u := range good {
		if err := ValidatePanelURL(u); err != nil {
			t.Errorf("ValidatePanelURL(%q) = %v, want ok", u, err)
		}
	}
	bad := []string{
		"http://zone.omeluvo.online",
		"http://192.168.1.10:8080",
		"http://10.0.0.5",
		"ws://panel.example.com",
		"ftp://panel.example.com",
		"panel.example.com",
		"https://user:pass@panel.example.com",
		"",
		"http://localhost.evil.example.com",
		"http://127.0.0.1.evil.example.com",
	}
	for _, u := range bad {
		if err := ValidatePanelURL(u); err == nil {
			t.Errorf("ValidatePanelURL(%q) = nil, want error", u)
		}
	}
}

func TestClientRefusesCleartextRegister(t *testing.T) {
	c := New("http://panel.example.com")
	_, err := c.Register(context.Background(), RegisterRequest{JoinToken: "secret-join"})
	if err == nil || !strings.Contains(err.Error(), "https") {
		t.Fatalf("register over http must be refused before sending token: %v", err)
	}
	if _, err := NewWithTLS("http://panel.example.com", TLSMaterial{}); err == nil {
		t.Fatal("NewWithTLS must refuse cleartext panel")
	}
}
