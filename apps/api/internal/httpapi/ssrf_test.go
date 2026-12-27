package httpapi

import (
	"net"
	"testing"
)

// #57: special-purpose ranges must not count as public.
func TestIsPublicIPSpecialRanges(t *testing.T) {
	for _, ip := range []string{
		"100.64.1.1", "100.127.255.254", // CGNAT
		"192.0.2.1", "198.51.100.1", "203.0.113.1", // documentation
		"198.18.0.1", "198.19.255.1", // benchmarking
		"192.0.0.1", "192.88.99.1", "240.0.0.1", "255.255.255.255",
		"2001:db8::1", "100::1", "2001:2::1", "fec0::1",
		"127.0.0.1", "10.0.0.1", "172.16.0.1", "192.168.1.1", "::1", "fe80::1",
	} {
		if isPublicIP(net.ParseIP(ip)) {
			t.Errorf("isPublicIP(%s) = true, want false", ip)
		}
	}
	for _, ip := range []string{"8.8.8.8", "1.1.1.1", "100.63.255.255", "100.128.0.1", "2606:4700:4700::1111"} {
		if !isPublicIP(net.ParseIP(ip)) {
			t.Errorf("isPublicIP(%s) = false, want true", ip)
		}
	}
}

// #57: loopback webhook URLs are dev-only.
func TestValidateWebhookURLProductionLoopback(t *testing.T) {
	for _, u := range []string{
		"http://127.0.0.1:8080/hook", "http://localhost/hook",
		"https://127.0.0.1/hook", "https://100.64.1.1/hook",
		"https://192.0.2.1/hook", "http://example.com/hook",
	} {
		if _, msg := validateWebhookURL(u, false); msg == "" {
			t.Errorf("validateWebhookURL(%s, prod) accepted", u)
		}
	}
	if _, msg := validateWebhookURL("http://127.0.0.1:9999/hook", true); msg != "" {
		t.Errorf("dev loopback rejected: %s", msg)
	}
	if _, msg := validateWebhookURL("https://8.8.8.8/hook", false); msg != "" {
		t.Errorf("public https rejected: %s", msg)
	}
}
