package httpapi

// Client IP resolution (audit issue #2).
//
// X-Forwarded-For is attacker-controlled unless the immediate peer is a
// proxy we trust. The header is therefore honoured only when RemoteAddr
// falls inside TRUSTED_PROXIES (config; default: trust nobody). When it
// is honoured, the chain is walked from the right, skipping trusted
// hops: the first untrusted address is the client, so a client that
// prepends spoofed entries cannot change the result. This IP feeds rate
// limiting, session records, node public IP and access logs, so getting
// it wrong would let one attacker rotate identities at will.

import (
	"net"
	"net/http"
	"net/netip"
	"strings"
)

// isTrustedProxy reports whether addr is inside a TRUSTED_PROXIES range.
func (s *Server) isTrustedProxy(addr netip.Addr) bool {
	addr = addr.Unmap()
	for _, prefix := range s.trustedProxies {
		if prefix.Contains(addr) {
			return true
		}
	}
	return false
}

// peerIP parses the immediate TCP peer (RemoteAddr). The second return
// value is false when RemoteAddr carries no parseable IP.
func peerIP(r *http.Request) (netip.Addr, bool) {
	host := r.RemoteAddr
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.Trim(strings.TrimSpace(host), "[]")
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return netip.Addr{}, false
	}
	return addr.Unmap(), true
}

// clientIP returns the real client IP for rate limiting / session /
// node-IP / logging. X-Forwarded-For is used only via trusted proxies.
func (s *Server) clientIP(r *http.Request) string {
	peer, ok := peerIP(r)
	if !ok {
		// Unparseable peer (should not happen with a real listener):
		// fall back to the raw host part, never to a spoofable header.
		host := r.RemoteAddr
		if i := strings.LastIndex(host, ":"); i > 0 {
			host = host[:i]
		}
		return strings.Trim(host, "[]")
	}
	if !s.isTrustedProxy(peer) {
		return peer.String()
	}
	// Peer is a trusted proxy: walk XFF + peer from the right, skipping
	// trusted hops. First untrusted hop is the client; if every hop is
	// trusted, the leftmost entry is. A malformed entry stops the walk
	// (the last trustworthy address wins) rather than being believed.
	chain := []netip.Addr{}
	for _, part := range strings.Split(r.Header.Get("X-Forwarded-For"), ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		addr, err := netip.ParseAddr(strings.Trim(part, "[]"))
		if err != nil {
			// Malformed hop: everything to its left is unverifiable.
			chain = chain[:0]
			break
		}
		chain = append(chain, addr.Unmap())
	}
	chain = append(chain, peer)
	for i := len(chain) - 1; i >= 0; i-- {
		if !s.isTrustedProxy(chain[i]) || i == 0 {
			return chain[i].String()
		}
	}
	return peer.String()
}
