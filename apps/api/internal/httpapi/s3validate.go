package httpapi

// S3 storage-settings validation (#78): mirror the agent-side guards
// (apps/agent/internal/backup) at save time so a bad endpoint is
// rejected in Settings instead of failing every backup later — or
// worse, pointing the agent at a metadata/link-local address. The
// agent re-validates and dial-guards regardless (defense in depth);
// this is the user-facing check.

import (
	"fmt"
	"net"
	"net/url"
	"strings"
)

func validateS3Settings(endpoint, bucket string) error {
	endpoint = strings.TrimSpace(endpoint)
	bucket = strings.TrimSpace(bucket)
	if bucket != "" {
		if len(bucket) < 3 || len(bucket) > 63 {
			return fmt.Errorf("bucket name must be 3-63 characters")
		}
		for i, r := range bucket {
			ok := (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '.'
			if !ok {
				return fmt.Errorf("bucket name %q has invalid character %q", bucket, r)
			}
			if (i == 0 || i == len(bucket)-1) && !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9') {
				return fmt.Errorf("bucket name %q must start and end with a letter or digit", bucket)
			}
		}
		if strings.Contains(bucket, "..") || net.ParseIP(bucket) != nil {
			return fmt.Errorf("bucket name %q is not a valid S3 bucket name", bucket)
		}
	}
	if endpoint == "" {
		return nil // default AWS endpoint
	}
	u, err := url.Parse(endpoint)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return fmt.Errorf("endpoint %q is not a valid http(s) URL", endpoint)
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return fmt.Errorf("endpoint %q must not contain credentials, query or fragment", endpoint)
	}
	host := u.Hostname()
	ip := net.ParseIP(host)
	if u.Scheme == "http" && !strings.EqualFold(host, "localhost") &&
		(ip == nil || !ip.IsLoopback()) {
		return fmt.Errorf("endpoint %q must use https (http allowed only for loopback)", endpoint)
	}
	if ip != nil && (ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsUnspecified() || ip.IsMulticast() ||
		ip.String() == "100.100.100.200" || ip.String() == "fd00:ec2::254") {
		return fmt.Errorf("endpoint %q points at a blocked metadata/link-local address", endpoint)
	}
	return nil
}
