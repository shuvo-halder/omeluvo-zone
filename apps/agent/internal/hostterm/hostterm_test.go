package hostterm

import (
	"os"
	"strings"
	"testing"
	"time"
)

func TestPTYEchoMarker(t *testing.T) {
	if _, err := os.Stat("/dev/ptmx"); err != nil {
		t.Skip("no /dev/ptmx")
	}
	sess, err := Start(80, 24)
	if err != nil {
		t.Skipf("cannot start PTY shell: %v", err)
	}
	defer sess.Close()

	// Interactive shell: prove it is a TTY and runs commands.
	if _, err := sess.Master.Write([]byte("echo OZ_MARKER_$((40+2)); tty; stty size\n")); err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	buf := make([]byte, 4096)
	deadline := time.Now().Add(10 * time.Second)
	_ = sess.Master.SetReadDeadline(deadline)
	for time.Now().Before(deadline) {
		n, err := sess.Master.Read(buf)
		if n > 0 {
			out.Write(buf[:n])
			if strings.Contains(out.String(), "OZ_MARKER_42") &&
				strings.Contains(out.String(), "/dev/pts/") &&
				strings.Contains(out.String(), "24 80") {
				break
			}
		}
		if err != nil {
			break
		}
	}
	got := out.String()
	if !strings.Contains(got, "OZ_MARKER_42") {
		t.Fatalf("marker not in PTY output: %q", got)
	}
	if !strings.Contains(got, "/dev/pts/") {
		t.Fatalf("shell not on a pts: %q", got)
	}
	if !strings.Contains(got, "24 80") {
		t.Fatalf("winsize not applied: %q", got)
	}
	// Resize then re-check.
	if err := Resize(sess.Master, 100, 40); err != nil {
		t.Fatal(err)
	}
	if _, err := sess.Master.Write([]byte("stty size\n")); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	_ = sess.Master.SetReadDeadline(time.Now().Add(5 * time.Second))
	for {
		n, err := sess.Master.Read(buf)
		if n > 0 {
			out.Write(buf[:n])
			if strings.Contains(out.String(), "40 100") {
				break
			}
		}
		if err != nil {
			break
		}
	}
	if !strings.Contains(out.String(), "40 100") {
		t.Fatalf("resize not applied: %q", out.String())
	}
}
