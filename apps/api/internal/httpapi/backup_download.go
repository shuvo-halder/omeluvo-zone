package httpapi

// Backup download (audit #10):
//
//   - S3 backups: return a SigV4 presigned GET URL (15 min) so the
//     browser downloads straight from the bucket — no size cap, no
//     panel/agent bandwidth. ?redirect=1 answers 302 to the URL.
//   - Local backups: stream chunk-by-chunk from the agent through
//     the panel to the browser (backup_chunk events, see hub.go).
//     The old 50MB cap and whole-file base64 buffering are gone;
//     neither side holds the whole archive in memory. An old agent
//     that still replies with one data_b64 result is handled as a
//     fallback (its own cap still applies until it is upgraded).

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"path"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/omeluvo-zone/api/internal/auth"
	"github.com/omeluvo-zone/api/internal/store"
)

const backupPresignExpiry = 15 * time.Minute

func (s *Server) handleDownloadBackup(w http.ResponseWriter, r *http.Request) {
	user, srv, b, ok := s.ownedBackup(w, r)
	if !ok {
		return
	}
	// Backup archive export needs member+ (viewers list only, #11).
	if role, _ := s.teamRole(user, srv.OwnerID); !requireRole(w, role, store.TeamRoleMember) {
		return
	}
	if b.Status != "completed" {
		writeError(w, http.StatusConflict, "not_completed", "Only a completed backup can be downloaded.")
		return
	}
	filename := path.Base(b.Path)
	if filename == "." || filename == "/" || filename == "" {
		filename = b.ID + ".tar.gz"
	}
	if b.Storage == "s3" {
		settings, found := s.store.StorageSettingsByOwner(srv.OwnerID)
		if !found || settings.S3Bucket == "" {
			writeError(w, http.StatusBadRequest, "storage_not_configured",
				"S3 storage is not configured (Settings -> Storage).")
			return
		}
		secret, err := s.decryptSecret(settings.S3SecretKeyEnc)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal_error", "Could not read S3 credentials.")
			return
		}
		presigned, err := s3PresignedGetURL(settings, secret, b.Path, backupPresignExpiry, time.Now().UTC())
		if err != nil {
			s.internalError(w, http.StatusInternalServerError, "internal_error", "Could not prepare the backup download.", err)
			return
		}
		s.audit(user.ID, "app.backup.download", srv.ID+" "+b.ID+" s3-presigned")
		if r.URL.Query().Get("redirect") == "1" {
			http.Redirect(w, r, presigned, http.StatusFound)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"download_url": presigned,
			"filename":     filename,
			"size_bytes":   b.SizeBytes,
			"expires_at":   time.Now().UTC().Add(backupPresignExpiry).Format(time.RFC3339),
		})
		return
	}
	s.streamLocalBackupDownload(w, r, user, srv, b, filename)
}

// streamLocalBackupDownload relays agent backup_chunk events to the
// HTTP response as they arrive.
func (s *Server) streamLocalBackupDownload(w http.ResponseWriter, r *http.Request, user store.User, srv store.Server, b store.Backup, filename string) {
	if !s.hub.AgentOnline(srv.NodeID) {
		writeError(w, http.StatusServiceUnavailable, "agent_offline", "The VPS agent is offline.")
		return
	}
	commandID := auth.NewID()
	stream := s.hub.OpenStream(commandID, srv.NodeID)
	defer s.hub.CloseStream(commandID)
	payload, _ := json.Marshal(map[string]any{"storage": b.Storage, "path": b.Path})
	if !s.hub.SendCommand(srv.NodeID, AgentCommand{
		CommandID: commandID, Action: "backup_download",
		Server: s.specForAction(srv, "backup_download"), Payload: payload,
	}) {
		writeError(w, http.StatusServiceUnavailable, "agent_offline", "The VPS agent is offline.")
		return
	}
	s.audit(user.ID, "app.backup.download", srv.ID+" "+b.ID+" local-stream")

	flusher, _ := w.(http.Flusher)
	started := false
	var expectedSeq int64 = 1
	timeout := time.NewTimer(30 * time.Minute)
	defer timeout.Stop()
	for {
		select {
		case <-r.Context().Done():
			return // browser went away; CloseStream unblocks the agent loop
		case <-timeout.C:
			if !started {
				writeError(w, http.StatusGatewayTimeout, "agent_timeout", "The VPS agent did not respond in time.")
			} else {
				s.logger.Printf("backup download %s: stream timed out mid-download", b.ID)
			}
			return
		case msg := <-stream.ch:
			switch msg.Event {
			case "backup_download_start":
				// Headers go out with the first chunk so an agent
				// error before any data can still be a JSON error.
				continue
			case "backup_chunk":
				if msg.Seq != expectedSeq {
					s.logger.Printf("backup download %s: chunk seq %d, want %d (aborting)", b.ID, msg.Seq, expectedSeq)
					return
				}
				expectedSeq++
				data, err := base64.StdEncoding.DecodeString(msg.DataB64)
				if err != nil {
					s.logger.Printf("backup download %s: bad chunk encoding: %v", b.ID, err)
					return
				}
				if !started {
					started = true
					w.Header().Set("Content-Type", "application/gzip")
					w.Header().Set("Content-Disposition",
						fmt.Sprintf("attachment; filename=%q", filename))
					if b.SizeBytes > 0 {
						w.Header().Set("Content-Length", strconv.FormatInt(b.SizeBytes, 10))
					}
					w.WriteHeader(http.StatusOK)
				}
				if _, err := w.Write(data); err != nil {
					return
				}
				if flusher != nil {
					flusher.Flush()
				}
			case "command_result":
				if msg.OK != nil && !*msg.OK {
					if !started {
						writeError(w, http.StatusBadGateway, "agent_error", msg.Error)
					} else {
						s.logger.Printf("backup download %s: agent error mid-stream: %s", b.ID, msg.Error)
					}
					return
				}
				if !started {
					// Old agent: single data_b64 result (its 50MB cap
					// applied agent-side). Serve it as the file.
					var res struct {
						DataB64 string `json:"data_b64"`
					}
					_ = json.Unmarshal(msg.Data, &res)
					data, err := base64.StdEncoding.DecodeString(res.DataB64)
					if err != nil || len(data) == 0 {
						writeError(w, http.StatusBadGateway, "agent_error",
							"Agent returned no backup data (upgrade the agent for large-backup streaming).")
						return
					}
					w.Header().Set("Content-Type", "application/gzip")
					w.Header().Set("Content-Disposition",
						fmt.Sprintf("attachment; filename=%q", filename))
					w.Header().Set("Content-Length", strconv.Itoa(len(data)))
					w.WriteHeader(http.StatusOK)
					_, _ = w.Write(data)
				}
				return
			}
		}
	}
}

// s3PresignedGetURL builds a SigV4 query-signed GET URL for an S3
// backup object (path-style, matching the agent client).
func s3PresignedGetURL(settings store.StorageSettings, secretKey, key string, expiry time.Duration, now time.Time) (string, error) {
	if settings.S3Bucket == "" || settings.S3AccessKey == "" || secretKey == "" {
		return "", fmt.Errorf("s3 storage is not fully configured (bucket/access key/secret key)")
	}
	endpoint := strings.TrimRight(strings.TrimSpace(settings.S3Endpoint), "/")
	if endpoint == "" {
		endpoint = "https://s3.amazonaws.com"
	}
	ep, err := url.Parse(endpoint)
	if err != nil || ep.Host == "" || (ep.Scheme != "http" && ep.Scheme != "https") {
		return "", fmt.Errorf("s3 endpoint %q is not a valid http(s) URL", settings.S3Endpoint)
	}
	region := settings.S3Region
	if region == "" {
		region = "us-east-1"
	}
	if expiry < time.Minute {
		expiry = time.Minute
	}
	if expiry > 7*24*time.Hour {
		expiry = 7 * 24 * time.Hour
	}
	parts := strings.Split(key, "/")
	for i := range parts {
		parts[i] = url.PathEscape(parts[i])
	}
	objectPath := "/" + settings.S3Bucket + "/" + strings.Join(parts, "/")
	amzDate := now.Format("20060102T150405Z")
	dateStamp := now.Format("20060102")
	scope := dateStamp + "/" + region + "/s3/aws4_request"
	query := url.Values{
		"X-Amz-Algorithm":     {"AWS4-HMAC-SHA256"},
		"X-Amz-Credential":    {settings.S3AccessKey + "/" + scope},
		"X-Amz-Date":          {amzDate},
		"X-Amz-Expires":       {strconv.FormatInt(int64(expiry/time.Second), 10)},
		"X-Amz-SignedHeaders": {"host"},
	}
	canonicalQuery := canonicalS3Query(query)
	canonical := strings.Join([]string{
		http.MethodGet, objectPath, canonicalQuery,
		"host:" + ep.Host + "\n", "host", "UNSIGNED-PAYLOAD",
	}, "\n")
	canonHash := sha256.Sum256([]byte(canonical))
	toSign := "AWS4-HMAC-SHA256\n" + amzDate + "\n" + scope + "\n" + hex.EncodeToString(canonHash[:])
	signature := hex.EncodeToString(hmacSHA256Bytes(s3SigningKey(secretKey, dateStamp, region), toSign))
	return endpoint + objectPath + "?" + canonicalQuery + "&X-Amz-Signature=" + signature, nil
}

func canonicalS3Query(q url.Values) string {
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

func hmacSHA256Bytes(key []byte, data string) []byte {
	h := hmac.New(sha256.New, key)
	h.Write([]byte(data))
	return h.Sum(nil)
}

func s3SigningKey(secretKey, dateStamp, region string) []byte {
	kDate := hmacSHA256Bytes([]byte("AWS4"+secretKey), dateStamp)
	kRegion := hmacSHA256Bytes(kDate, region)
	kService := hmacSHA256Bytes(kRegion, "s3")
	return hmacSHA256Bytes(kService, "aws4_request")
}
