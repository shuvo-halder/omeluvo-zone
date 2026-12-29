package backup

// Large-backup S3 support (audit #10): multipart upload with
// per-part retry and abort-on-failure, plus SigV4 presigned GET URLs
// so panel downloads of S3 backups go straight from the bucket to
// the browser instead of through the agent/panel.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Upload stores body at key, choosing single PUT vs multipart by
// size: objects up to one part (default 8 MiB, PartSizeBytes to
// configure) use Put; larger objects use multipart upload
// (initiate -> upload parts with retry -> complete; abort on any
// failure so no orphaned parts are billed). size may be -1 when
// unknown: the first part is buffered to decide.
func (c S3Config) Upload(ctx context.Context, key string, body io.Reader, size int64) error {
	if err := c.validate(); err != nil {
		return err
	}
	partSize := c.partSize()
	if size >= 0 && size <= partSize {
		return c.Put(ctx, key, body, size)
	}
	if size < 0 {
		// Buffer the first part: if the whole object fits, single PUT.
		first := make([]byte, partSize)
		n, err := io.ReadFull(body, first)
		switch err {
		case nil:
			return c.multipart(ctx, key, first, body)
		case io.EOF, io.ErrUnexpectedEOF:
			return c.Put(ctx, key, bytes.NewReader(first[:n]), int64(n))
		default:
			return fmt.Errorf("s3 upload: read backup: %w", err)
		}
	}
	return c.multipart(ctx, key, nil, body)
}

type completedPart struct {
	PartNumber int    `xml:"PartNumber"`
	ETag       string `xml:"ETag"`
}

func (c S3Config) multipart(ctx context.Context, key string, firstPart []byte, rest io.Reader) error {
	uploadID, err := c.initiateMultipart(ctx, key)
	if err != nil {
		return err
	}
	parts, err := c.uploadParts(ctx, key, uploadID, firstPart, rest)
	if err != nil {
		c.abortMultipart(key, uploadID)
		return err
	}
	if err := c.completeMultipart(ctx, key, uploadID, parts); err != nil {
		c.abortMultipart(key, uploadID)
		return err
	}
	return nil
}

func (c S3Config) initiateMultipart(ctx context.Context, key string) (string, error) {
	resp, err := c.doQuery(ctx, http.MethodPost, key, url.Values{"uploads": {""}}, nil, 0)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return "", s3ResponseError("initiate multipart upload", resp)
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	uploadID := xmlTag(string(body), "UploadId")
	if uploadID == "" {
		return "", fmt.Errorf("s3 initiate multipart upload: no UploadId in response: %s",
			strings.TrimSpace(string(body)))
	}
	return uploadID, nil
}

func (c S3Config) uploadParts(ctx context.Context, key, uploadID string, firstPart []byte, rest io.Reader) ([]completedPart, error) {
	partSize := c.partSize()
	var parts []completedPart
	partNumber := 0
	upload := func(data []byte) error {
		partNumber++
		etag, err := c.uploadPartWithRetry(ctx, key, uploadID, partNumber, data)
		if err != nil {
			return err
		}
		parts = append(parts, completedPart{PartNumber: partNumber, ETag: etag})
		return nil
	}
	if firstPart != nil {
		if err := upload(firstPart); err != nil {
			return nil, err
		}
	}
	buf := make([]byte, partSize)
	for {
		n, err := io.ReadFull(rest, buf)
		if n > 0 {
			if uerr := upload(buf[:n]); uerr != nil {
				return nil, uerr
			}
		}
		switch err {
		case nil:
			continue
		case io.EOF, io.ErrUnexpectedEOF:
			if len(parts) == 0 {
				return nil, fmt.Errorf("s3 multipart upload: empty backup")
			}
			return parts, nil
		default:
			return nil, fmt.Errorf("s3 multipart upload: read backup: %w", err)
		}
	}
}

// uploadPartWithRetry retries transient failures (network, 5xx,
// 429) with linear backoff; 4xx credential/bucket errors fail fast
// with the gateway's error code.
func (c S3Config) uploadPartWithRetry(ctx context.Context, key, uploadID string, partNumber int, data []byte) (string, error) {
	attempts := c.maxPartAttempts
	if attempts <= 0 {
		attempts = 3
	}
	backoff := c.retryBackoff
	if backoff <= 0 {
		backoff = time.Second
	}
	query := url.Values{
		"partNumber": {strconv.Itoa(partNumber)},
		"uploadId":   {uploadID},
	}
	var lastErr error
	for attempt := 1; attempt <= attempts; attempt++ {
		resp, err := c.doQuery(ctx, http.MethodPut, key, query, bytes.NewReader(data), int64(len(data)))
		if err != nil {
			lastErr = err
		} else {
			etag := resp.Header.Get("ETag")
			if resp.StatusCode/100 == 2 {
				resp.Body.Close()
				if etag == "" {
					return "", fmt.Errorf("s3 upload part %d: gateway returned no ETag", partNumber)
				}
				return etag, nil
			}
			lastErr = s3ResponseError(fmt.Sprintf("upload part %d", partNumber), resp)
			resp.Body.Close()
			if resp.StatusCode < 500 && resp.StatusCode != http.StatusTooManyRequests {
				return "", lastErr // credentials/bucket: retrying cannot help
			}
		}
		if attempt < attempts {
			select {
			case <-ctx.Done():
				return "", ctx.Err()
			case <-time.After(backoff * time.Duration(attempt)):
			}
		}
	}
	return "", fmt.Errorf("s3 upload part %d failed after %d attempts: %w", partNumber, attempts, lastErr)
}

func (c S3Config) completeMultipart(ctx context.Context, key, uploadID string, parts []completedPart) error {
	var buf bytes.Buffer
	buf.WriteString("<CompleteMultipartUpload>")
	for _, p := range parts {
		partXML, err := xml.Marshal(p)
		if err != nil {
			return err
		}
		buf.WriteString("<Part>")
		buf.Write(partXML)
		buf.WriteString("</Part>")
	}
	buf.WriteString("</CompleteMultipartUpload>")
	resp, err := c.doQuery(ctx, http.MethodPost, key,
		url.Values{"uploadId": {uploadID}}, bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode/100 != 2 {
		return s3ResponseError("complete multipart upload",
			&http.Response{Status: resp.Status, Body: io.NopCloser(bytes.NewReader(body))})
	}
	// S3 can return 200 with an embedded <Error> for complete.
	if code := xmlTag(string(body), "Code"); code != "" {
		return fmt.Errorf("s3 complete multipart upload: %s: %s", code, xmlTag(string(body), "Message"))
	}
	return nil
}

// abortMultipart best-effort aborts so uploaded parts are not billed.
// Uses a fresh short context: the caller's may already be cancelled.
func (c S3Config) abortMultipart(key, uploadID string) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	resp, err := c.doQuery(ctx, http.MethodDelete, key, url.Values{"uploadId": {uploadID}}, nil, -1)
	if err == nil {
		resp.Body.Close()
	}
}

// PresignedGetURL returns a SigV4 query-signed GET URL valid for
// expiry (clamped 1 minute – 7 days, the SigV4 maximum).
func (c S3Config) PresignedGetURL(key string, expiry time.Duration) (string, error) {
	return c.presignedGetURLAt(key, expiry, time.Now().UTC())
}

func (c S3Config) presignedGetURLAt(key string, expiry time.Duration, now time.Time) (string, error) {
	if err := c.validate(); err != nil {
		return "", err
	}
	if err := validateObjectKey(key); err != nil {
		return "", err
	}
	if expiry < time.Minute {
		expiry = time.Minute
	}
	if expiry > 7*24*time.Hour {
		expiry = 7 * 24 * time.Hour
	}
	amzDate := now.Format("20060102T150405Z")
	dateStamp := now.Format("20060102")
	scope := dateStamp + "/" + c.region() + "/s3/aws4_request"
	query := url.Values{
		"X-Amz-Algorithm":     {"AWS4-HMAC-SHA256"},
		"X-Amz-Credential":    {c.AccessKey + "/" + scope},
		"X-Amz-Date":          {amzDate},
		"X-Amz-Expires":       {strconv.FormatInt(int64(expiry/time.Second), 10)},
		"X-Amz-SignedHeaders": {"host"},
	}
	objectURL := c.url(key)
	parsed, err := url.Parse(objectURL)
	if err != nil {
		return "", fmt.Errorf("s3: endpoint %q: %w", c.endpoint(), err)
	}
	canonical := strings.Join([]string{
		http.MethodGet, parsed.EscapedPath(), canonicalQuery(query),
		"host:" + parsed.Host + "\n", "host", "UNSIGNED-PAYLOAD",
	}, "\n")
	canonHash := sha256.Sum256([]byte(canonical))
	toSign := "AWS4-HMAC-SHA256\n" + amzDate + "\n" + scope + "\n" + hex.EncodeToString(canonHash[:])
	signature := hex.EncodeToString(hmacSHA256(c.signingKey(dateStamp), toSign))
	return objectURL + "?" + canonicalQuery(query) + "&X-Amz-Signature=" + signature, nil
}
