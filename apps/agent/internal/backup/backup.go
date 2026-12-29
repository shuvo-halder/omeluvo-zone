// Package backup creates/restores tar.gz archives of app volumes and
// talks to S3-compatible storage (minimal SigV4 client, path-style).
package backup

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Archive writes volumes (name -> host dir) plus extra in-memory files
// (e.g. database dumps under "_dumps/") as a gzipped tar to w.
// Symlinks are stored as symlinks only when their target stays relative;
// absolute/escaping links are skipped (restore rejects them anyway).
func Archive(w io.Writer, volumes map[string]string, extra map[string][]byte) error {
	gz := gzip.NewWriter(w)
	tw := tar.NewWriter(gz)
	names := make([]string, 0, len(volumes))
	for n := range volumes {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, vol := range names {
		root := volumes[vol]
		err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil // unreadable entries are skipped, not fatal
			}
			rel, err := filepath.Rel(root, path)
			if err != nil || rel == "." {
				return nil
			}
			info, err := d.Info()
			if err != nil {
				return nil
			}
			var link string
			if d.Type()&fs.ModeSymlink != 0 {
				target, err := os.Readlink(path)
				if err != nil || filepath.IsAbs(target) || strings.Contains(target, "..") {
					return nil
				}
				link = target
			}
			hdr, err := tar.FileInfoHeader(info, link)
			if err != nil {
				return nil
			}
			hdr.Name = vol + "/" + filepath.ToSlash(rel)
			if err := tw.WriteHeader(hdr); err != nil {
				return err
			}
			if d.Type().IsRegular() {
				f, err := os.Open(path)
				if err != nil {
					return nil
				}
				_, copyErr := io.Copy(tw, f)
				f.Close()
				if copyErr != nil {
					return copyErr
				}
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
	extraNames := make([]string, 0, len(extra))
	for n := range extra {
		extraNames = append(extraNames, n)
	}
	sort.Strings(extraNames)
	for _, name := range extraNames {
		data := extra[name]
		if err := tw.WriteHeader(&tar.Header{
			Name: name, Mode: 0o600, Size: int64(len(data)), ModTime: time.Now().UTC(),
		}); err != nil {
			return err
		}
		if _, err := tw.Write(data); err != nil {
			return err
		}
	}
	if err := tw.Close(); err != nil {
		return err
	}
	return gz.Close()
}

// Restore safety caps (audit #69): a crafted archive must not fill
// the disk (gzip bomb) or exhaust memory with entry metadata.
var (
	maxRestoreUncompressedBytes int64 = 20 << 30 // 20 GiB total
	maxRestoreEntries                 = 1_000_000
)

// validateArchive walks the whole tar listing without extracting:
// gzip/tar must parse to EOF, no entry may traverse outside its
// volume (absolute or ".." names, escaping symlink targets), and the
// total uncompressed size (actual bytes read, not just header claims)
// and entry count must stay under the caps. Entries for unknown
// volumes and _dumps/ are allowed (skipped at extract) but still
// counted and traversal-checked.
func validateArchive(r io.Reader) error {
	gz, err := gzip.NewReader(r)
	if err != nil {
		return fmt.Errorf("backup is not gzip: %w", err)
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	var total int64
	entries := 0
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return fmt.Errorf("backup archive is corrupt: %w", err)
		}
		entries++
		if entries > maxRestoreEntries {
			return fmt.Errorf("backup has too many entries (max %d)", maxRestoreEntries)
		}
		name := filepath.ToSlash(hdr.Name)
		if strings.HasPrefix(name, "/") {
			return fmt.Errorf("backup entry has absolute path: %s", hdr.Name)
		}
		for _, seg := range strings.Split(name, "/") {
			if seg == ".." {
				return fmt.Errorf("backup entry escapes volume: %s", hdr.Name)
			}
		}
		if hdr.Typeflag == tar.TypeSymlink || hdr.Typeflag == tar.TypeLink {
			if filepath.IsAbs(hdr.Linkname) || strings.Contains(filepath.ToSlash(hdr.Linkname), "../") ||
				strings.HasSuffix(filepath.ToSlash(hdr.Linkname), "/..") || hdr.Linkname == ".." {
				return fmt.Errorf("backup entry has escaping link target: %s -> %s", hdr.Name, hdr.Linkname)
			}
		}
		if hdr.Size < 0 {
			return fmt.Errorf("backup entry has negative size: %s", hdr.Name)
		}
		// Read the entry body so a truncated/lying archive fails here,
		// before any volume is wiped, and count actual bytes.
		n, err := io.Copy(io.Discard, io.LimitReader(tr, maxRestoreUncompressedBytes-total+1))
		total += n
		if err != nil {
			return fmt.Errorf("backup archive is corrupt: %w", err)
		}
		if total > maxRestoreUncompressedBytes {
			return fmt.Errorf("backup uncompressed size exceeds %d bytes", maxRestoreUncompressedBytes)
		}
	}
}

// Extract restores an archive into volumes (name -> host dir). The
// archive is fully validated first (validateArchive) and only then
// are existing volume contents wiped, so a corrupt or malicious
// backup never destroys the current data (audit #69). The stream is
// spooled to a temp file because validation needs a full pass before
// extraction and S3 sources are not seekable. Entries escaping their
// volume (absolute, "..", symlink/hardlink tricks) are rejected.
func Extract(r io.Reader, volumes map[string]string) error {
	tmp, err := os.CreateTemp("", "oz-restore-*.tar.gz")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	// Compressed spool cap: a valid archive under the uncompressed cap
	// is never materially larger than that cap.
	if _, err := io.Copy(tmp, io.LimitReader(r, maxRestoreUncompressedBytes+(1<<30)+1)); err != nil {
		return fmt.Errorf("read backup: %w", err)
	}
	if info, err := tmp.Stat(); err == nil && info.Size() > maxRestoreUncompressedBytes+(1<<30) {
		return fmt.Errorf("backup archive too large")
	}
	if _, err := tmp.Seek(0, io.SeekStart); err != nil {
		return err
	}
	if err := validateArchive(tmp); err != nil {
		return err
	}
	if _, err := tmp.Seek(0, io.SeekStart); err != nil {
		return err
	}
	r = tmp
	for _, dir := range volumes {
		entries, err := os.ReadDir(dir)
		if err != nil {
			if os.IsNotExist(err) {
				if err := os.MkdirAll(dir, 0o755); err != nil {
					return err
				}
				continue
			}
			return err
		}
		for _, e := range entries {
			if err := os.RemoveAll(filepath.Join(dir, e.Name())); err != nil {
				return err
			}
		}
	}
	gz, err := gzip.NewReader(r)
	if err != nil {
		return fmt.Errorf("backup is not gzip: %w", err)
	}
	tr := tar.NewReader(gz)
	var extracted int64
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		name := strings.TrimPrefix(filepath.ToSlash(hdr.Name), "./")
		vol, rel, found := strings.Cut(name, "/")
		dir, ok := volumes[vol]
		if !found || !ok {
			continue // _dumps/ and unknown volumes are not extracted to disk
		}
		if rel == "" || strings.HasPrefix(rel, "/") {
			continue
		}
		for _, seg := range strings.Split(rel, "/") {
			if seg == ".." {
				return fmt.Errorf("backup entry escapes volume: %s", hdr.Name)
			}
		}
		target := filepath.Join(dir, filepath.FromSlash(rel))
		if target != dir && !strings.HasPrefix(target, dir+string(os.PathSeparator)) {
			return fmt.Errorf("backup entry escapes volume: %s", hdr.Name)
		}
		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, fs.FileMode(hdr.Mode).Perm()|0o700); err != nil {
				return err
			}
		case tar.TypeReg:
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			// A planted symlink in a parent dir must not redirect writes.
			if resolved, err := filepath.EvalSymlinks(filepath.Dir(target)); err == nil {
				if resolved != dir && !strings.HasPrefix(resolved, dir+string(os.PathSeparator)) {
					return fmt.Errorf("backup entry escapes via symlink: %s", hdr.Name)
				}
			}
			f, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, fs.FileMode(hdr.Mode).Perm())
			if err != nil {
				return err
			}
			// Defense in depth: validation already capped the total.
			n, err := io.Copy(f, io.LimitReader(tr, maxRestoreUncompressedBytes-extracted+1))
			extracted += n
			f.Close()
			if err != nil {
				return err
			}
			if extracted > maxRestoreUncompressedBytes {
				return fmt.Errorf("backup uncompressed size exceeds %d bytes", maxRestoreUncompressedBytes)
			}
		case tar.TypeSymlink:
			if filepath.IsAbs(hdr.Linkname) || strings.Contains(hdr.Linkname, "..") {
				continue
			}
			_ = os.MkdirAll(filepath.Dir(target), 0o755)
			_ = os.Remove(target)
			_ = os.Symlink(hdr.Linkname, target)
		default:
			// Hardlinks/devices/fifos are never restored.
			continue
		}
	}
}

// --- S3-compatible client (SigV4, path-style) ------------------------------

// S3Config is a customer-provided bucket target.
type S3Config struct {
	Endpoint  string `json:"endpoint"`
	Bucket    string `json:"bucket"`
	Region    string `json:"region"`
	AccessKey string `json:"access_key"`
	SecretKey string `json:"secret_key"`
	// PartSizeBytes is the multipart part size (audit #10). 0 = 8 MiB
	// default. Real S3 requires parts (except the last) >= 5 MiB;
	// smaller values are honoured as-is for S3-compatible stores and
	// tests. Objects up to one part use a single PUT.
	PartSizeBytes int64 `json:"part_size_bytes,omitempty"`

	httpClient      *http.Client  // tests
	maxPartAttempts int           // tests; 0 = 3
	retryBackoff    time.Duration // tests; 0 = 1s base
}

const defaultS3PartSize = 8 << 20

func (c S3Config) partSize() int64 {
	if c.PartSizeBytes > 0 {
		return c.PartSizeBytes
	}
	return defaultS3PartSize
}

// guardedS3Client is the production S3 HTTP client (#78 SSRF
// guards): redirects may not cross hosts or downgrade to cleartext,
// and the dialer resolves the endpoint host itself and refuses
// metadata/link-local addresses, so a customer-supplied endpoint
// (or DNS rebinding) cannot point the root agent at the cloud
// metadata service or other link-local targets. Private/LAN
// addresses stay allowed for self-hosted S3 (MinIO etc.) — scheme
// validation in validate() still requires https off-loopback.
var guardedS3Client = &http.Client{
	Transport: &http.Transport{
		DialContext:           guardedDialContext,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 60 * time.Second,
		IdleConnTimeout:       90 * time.Second,
	},
	CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 5 {
			return fmt.Errorf("s3: too many redirects")
		}
		if !strings.EqualFold(req.URL.Host, via[0].URL.Host) {
			return fmt.Errorf("s3: cross-host redirect to %s refused", req.URL.Host)
		}
		if via[0].URL.Scheme == "https" && req.URL.Scheme != "https" {
			return fmt.Errorf("s3: redirect downgrade to http refused")
		}
		return nil
	},
}

func (c S3Config) client() *http.Client {
	if c.httpClient != nil {
		return c.httpClient
	}
	return guardedS3Client
}

// blockedS3IP reports addresses the agent must never dial for S3:
// link-local (incl. 169.254.169.254 cloud metadata), unspecified,
// multicast, and known metadata IPs outside link-local ranges.
func blockedS3IP(ip net.IP) bool {
	if ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsUnspecified() || ip.IsMulticast() {
		return true
	}
	if ip4 := ip.To4(); ip4 != nil && ip4[0] == 0 {
		return true
	}
	switch ip.String() {
	case "100.100.100.200", "fd00:ec2::254": // Alibaba / AWS IMDS v6
		return true
	}
	return false
}

func guardedDialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	var ips []net.IP
	if ip := net.ParseIP(host); ip != nil {
		ips = []net.IP{ip}
	} else {
		addrs, err := net.DefaultResolver.LookupIPAddr(ctx, host)
		if err != nil {
			return nil, err
		}
		for _, a := range addrs {
			ips = append(ips, a.IP)
		}
	}
	dialer := &net.Dialer{Timeout: 10 * time.Second}
	var lastErr error
	for _, ip := range ips {
		if blockedS3IP(ip) {
			lastErr = fmt.Errorf("s3: endpoint resolves to blocked address %s (metadata/link-local)", ip)
			continue
		}
		conn, err := dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
		if err == nil {
			return conn, nil
		}
		lastErr = err
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("s3: endpoint %s did not resolve", host)
	}
	return nil, lastErr
}

// validateBucketName enforces S3 bucket naming (also keeps the
// bucket a single safe path segment in path-style URLs).
func validateBucketName(bucket string) error {
	if len(bucket) < 3 || len(bucket) > 63 {
		return fmt.Errorf("s3: bucket name must be 3-63 characters")
	}
	for i, r := range bucket {
		ok := (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '.'
		if !ok {
			return fmt.Errorf("s3: bucket name %q has invalid character %q", bucket, r)
		}
		if (i == 0 || i == len(bucket)-1) && !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9') {
			return fmt.Errorf("s3: bucket name %q must start and end with a letter or digit", bucket)
		}
	}
	if strings.Contains(bucket, "..") {
		return fmt.Errorf("s3: bucket name %q must not contain consecutive dots", bucket)
	}
	if ip := net.ParseIP(bucket); ip != nil {
		return fmt.Errorf("s3: bucket name %q must not be an IP address", bucket)
	}
	return nil
}

// validateObjectKey rejects traversal-ish keys: backup keys are
// panel-generated (omeluvo/<app>/<backup>.tar.gz), so anything with
// "..", a leading slash, backslashes or control characters is a bug
// or an attack, never a legitimate key.
func validateObjectKey(key string) error {
	if key == "" || len(key) > 1024 {
		return fmt.Errorf("s3: invalid object key length")
	}
	if strings.HasPrefix(key, "/") || strings.Contains(key, "\\") {
		return fmt.Errorf("s3: invalid object key %q", key)
	}
	for _, seg := range strings.Split(key, "/") {
		if seg == ".." || seg == "." {
			return fmt.Errorf("s3: object key %q contains traversal segment", key)
		}
	}
	for _, r := range key {
		if r < 0x20 || r == 0x7f {
			return fmt.Errorf("s3: object key contains control characters")
		}
	}
	return nil
}

// validate fails fast with a clear, actionable error instead of an
// opaque gateway 403 when credentials/endpoint are wrong (audit #10).
func (c S3Config) validate() error {
	if strings.TrimSpace(c.Bucket) == "" {
		return fmt.Errorf("s3: bucket is not configured (Settings -> Storage)")
	}
	if strings.TrimSpace(c.AccessKey) == "" || strings.TrimSpace(c.SecretKey) == "" {
		return fmt.Errorf("s3: access key / secret key are not configured (Settings -> Storage)")
	}
	if err := validateBucketName(strings.TrimSpace(c.Bucket)); err != nil {
		return err
	}
	if ep := strings.TrimSpace(c.Endpoint); ep != "" {
		u, err := url.Parse(ep)
		if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
			return fmt.Errorf("s3: endpoint %q is not a valid http(s) URL", c.Endpoint)
		}
		if u.User != nil || u.RawQuery != "" || u.Fragment != "" {
			return fmt.Errorf("s3: endpoint %q must not contain credentials, query or fragment", c.Endpoint)
		}
		// https required except loopback (#78): SigV4 headers and
		// backup contents must not cross the network in cleartext.
		if u.Scheme == "http" {
			host := u.Hostname()
			ip := net.ParseIP(host)
			if !strings.EqualFold(host, "localhost") && (ip == nil || !ip.IsLoopback()) {
				return fmt.Errorf("s3: endpoint %q must use https (http allowed only for loopback)", c.Endpoint)
			}
		}
		if ip := net.ParseIP(u.Hostname()); ip != nil && blockedS3IP(ip) {
			return fmt.Errorf("s3: endpoint %q points at a blocked metadata/link-local address", c.Endpoint)
		}
	}
	return nil
}

func (c S3Config) endpoint() string {
	endpoint := strings.TrimRight(strings.TrimSpace(c.Endpoint), "/")
	if endpoint == "" {
		endpoint = "https://s3.amazonaws.com"
	}
	return endpoint
}

func (c S3Config) region() string {
	if c.Region == "" {
		return "us-east-1"
	}
	return c.Region
}

func (c S3Config) url(key string) string {
	parts := strings.Split(key, "/")
	for i := range parts {
		parts[i] = url.PathEscape(parts[i])
	}
	return c.endpoint() + "/" + url.PathEscape(c.Bucket) + "/" + strings.Join(parts, "/")
}

func hmacSHA256(key []byte, data string) []byte {
	h := hmac.New(sha256.New, key)
	h.Write([]byte(data))
	return h.Sum(nil)
}

func (c S3Config) signingKey(dateStamp string) []byte {
	kDate := hmacSHA256([]byte("AWS4"+c.SecretKey), dateStamp)
	kRegion := hmacSHA256(kDate, c.region())
	kService := hmacSHA256(kRegion, "s3")
	return hmacSHA256(kService, "aws4_request")
}

// canonicalQuery renders query values in SigV4 canonical form
// (sorted keys, URI-encoded; empty value for flag params like uploads).
func canonicalQuery(q url.Values) string {
	keys := make([]string, 0, len(q))
	for k := range q {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		for _, v := range q[k] {
			parts = append(parts, url.QueryEscape(k)+"="+url.QueryEscape(v))
		}
	}
	return strings.Join(parts, "&")
}

func (c S3Config) do(ctx context.Context, method, key string, body io.Reader, size int64) (*http.Response, error) {
	return c.doQuery(ctx, method, key, nil, body, size)
}

func (c S3Config) doQuery(ctx context.Context, method, key string, query url.Values, body io.Reader, size int64) (*http.Response, error) {
	if err := c.validate(); err != nil {
		return nil, err
	}
	if err := validateObjectKey(key); err != nil {
		return nil, err
	}
	rawURL := c.url(key)
	if len(query) > 0 {
		rawURL += "?" + canonicalQuery(query)
	}
	req, err := http.NewRequestWithContext(ctx, method, rawURL, body)
	if err != nil {
		return nil, fmt.Errorf("s3: build request for endpoint %s: %w", c.endpoint(), err)
	}
	if size >= 0 {
		req.ContentLength = size
	}
	now := time.Now().UTC()
	amzDate := now.Format("20060102T150405Z")
	dateStamp := now.Format("20060102")
	payloadHash := "UNSIGNED-PAYLOAD"
	req.Header.Set("x-amz-date", amzDate)
	req.Header.Set("x-amz-content-sha256", payloadHash)
	canonicalHeaders := "host:" + req.URL.Host + "\nx-amz-content-sha256:" + payloadHash + "\nx-amz-date:" + amzDate + "\n"
	signedHeaders := "host;x-amz-content-sha256;x-amz-date"
	canonical := strings.Join([]string{method, req.URL.EscapedPath(), canonicalQuery(query), canonicalHeaders, signedHeaders, payloadHash}, "\n")
	scope := dateStamp + "/" + c.region() + "/s3/aws4_request"
	canonHash := sha256.Sum256([]byte(canonical))
	toSign := "AWS4-HMAC-SHA256\n" + amzDate + "\n" + scope + "\n" + hex.EncodeToString(canonHash[:])
	signature := hex.EncodeToString(hmacSHA256(c.signingKey(dateStamp), toSign))
	req.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential="+c.AccessKey+"/"+scope+
		", SignedHeaders="+signedHeaders+", Signature="+signature)
	resp, err := c.client().Do(req)
	if err != nil {
		return nil, fmt.Errorf("s3: request to endpoint %s failed (check endpoint/network): %w", c.endpoint(), err)
	}
	return resp, nil
}

// s3ResponseError turns an S3 XML error body into a clear message
// naming the gateway error code (InvalidAccessKeyId,
// SignatureDoesNotMatch, NoSuchBucket, ...) so bad credentials or a
// wrong endpoint/bucket are diagnosable from the backup record.
func s3ResponseError(op string, resp *http.Response) error {
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	body := strings.TrimSpace(string(b))
	code := xmlTag(body, "Code")
	message := xmlTag(body, "Message")
	switch {
	case code != "" && message != "":
		return fmt.Errorf("s3 %s: %s (%s: %s)", op, resp.Status, code, message)
	case code != "":
		return fmt.Errorf("s3 %s: %s (%s)", op, resp.Status, code)
	case body != "":
		return fmt.Errorf("s3 %s: %s: %s", op, resp.Status, body)
	default:
		return fmt.Errorf("s3 %s: %s", op, resp.Status)
	}
}

// xmlTag extracts <tag>...</tag> text without a full XML parse
// (error bodies from S3-compatible stores are not always valid XML).
func xmlTag(body, tag string) string {
	open, close := "<"+tag+">", "</"+tag+">"
	i := strings.Index(body, open)
	if i < 0 {
		return ""
	}
	rest := body[i+len(open):]
	j := strings.Index(rest, close)
	if j < 0 {
		return ""
	}
	return strings.TrimSpace(rest[:j])
}

// Put uploads an object with a single PUT (small objects; see Upload
// for the multipart path used for large backups).
func (c S3Config) Put(ctx context.Context, key string, body io.Reader, size int64) error {
	resp, err := c.do(ctx, http.MethodPut, key, body, size)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return s3ResponseError("put", resp)
	}
	return nil
}

// Get downloads an object; caller closes the body.
func (c S3Config) Get(ctx context.Context, key string) (io.ReadCloser, error) {
	resp, err := c.do(ctx, http.MethodGet, key, nil, -1)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode/100 != 2 {
		defer resp.Body.Close()
		return nil, s3ResponseError("get", resp)
	}
	return resp.Body, nil
}

// Delete removes an object (missing is success).
func (c S3Config) Delete(ctx context.Context, key string) error {
	resp, err := c.do(ctx, http.MethodDelete, key, nil, -1)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 && resp.StatusCode != http.StatusNotFound {
		return s3ResponseError("delete", resp)
	}
	return nil
}
