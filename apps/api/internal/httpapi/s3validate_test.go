package httpapi

import "testing"

// Audit #78: storage settings validated at save time.
func TestValidateS3Settings78(t *testing.T) {
	bad := [][2]string{
		{"http://s3.example.com", "backups"},
		{"https://169.254.169.254", "backups"},
		{"https://user:pass@s3.example.com", "backups"},
		{"https://s3.example.com", "Bad_Bucket"},
		{"https://s3.example.com", "ab"},
		{"not a url", "backups"},
	}
	for _, tc := range bad {
		if err := validateS3Settings(tc[0], tc[1]); err == nil {
			t.Errorf("validateS3Settings(%q, %q) accepted", tc[0], tc[1])
		}
	}
	good := [][2]string{
		{"", "backups"},
		{"https://s3.amazonaws.com", "backups"},
		{"http://127.0.0.1:9000", "backups"},
		{"https://minio.example.com:9000", "my-backups.1"},
		{"", ""}, // clearing settings
	}
	for _, tc := range good {
		if err := validateS3Settings(tc[0], tc[1]); err != nil {
			t.Errorf("validateS3Settings(%q, %q) = %v", tc[0], tc[1], err)
		}
	}
}
