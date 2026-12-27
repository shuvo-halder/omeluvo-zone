package sysinfo

import "testing"

// #70: the agent reports the real distro name/version, not "linux".
func TestParseOSRelease(t *testing.T) {
	cases := []struct{ in, want string }{
		{"NAME=\"Ubuntu\"\nVERSION_ID=\"24.04\"\nPRETTY_NAME=\"Ubuntu 24.04.1 LTS\"\n", "Ubuntu 24.04"},
		{"NAME=\"Rocky Linux\"\nVERSION_ID=\"9.4\"\n", "Rocky Linux 9.4"},
		{"NAME='Debian GNU/Linux'\nVERSION_ID=\"12\"\n", "Debian GNU/Linux 12"},
		{"PRETTY_NAME=\"Fedora Linux 41 (Server Edition)\"\n", "Fedora Linux 41 (Server Edition)"},
		{"NAME=\"AlmaLinux 9.4\"\nVERSION_ID=\"9.4\"\n", "AlmaLinux 9.4"},
		{"ID=ubuntu\n", ""},
		{"", ""},
		{"# comment\n\nNAME=CentOS Stream\nVERSION_ID=9\n", "CentOS Stream 9"},
	}
	for _, c := range cases {
		if got := parseOSRelease(c.in); got != c.want {
			t.Errorf("parseOSRelease(%q) = %q, want %q", c.in, got, c.want)
		}
	}
	if Collect().OS == "" {
		t.Fatal("Collect().OS must never be empty")
	}
}
