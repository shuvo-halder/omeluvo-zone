package config

import (
	"testing"
	"time"
)

func TestParseTrustedProxies(t *testing.T) {
	if got, err := ParseTrustedProxies(""); err != nil || len(got) != 0 {
		t.Fatalf("empty: got %v err %v, want none", got, err)
	}
	got, err := ParseTrustedProxies("172.28.0.2/32, 10.0.0.0/8, ::1, 192.0.2.1")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 4 {
		t.Fatalf("got %v want 4 prefixes", got)
	}
	if got[3].String() != "192.0.2.1/32" {
		t.Fatalf("bare IP not host prefix: %v", got[3])
	}
	if _, err := ParseTrustedProxies("not-an-ip"); err == nil {
		t.Fatal("invalid entry accepted")
	}
	if _, err := ParseTrustedProxies("10.0.0.0/33"); err == nil {
		t.Fatal("invalid CIDR accepted")
	}
}

// #50: default join-token TTL must outlast a slow Docker install.
func TestJoinTokenTTLDefault(t *testing.T) {
	t.Setenv("JOIN_TOKEN_TTL_MINUTES", "")
	if got := Load().JoinTokenTTL; got != 2*time.Hour {
		t.Fatalf("default JoinTokenTTL = %v, want 2h", got)
	}
}
