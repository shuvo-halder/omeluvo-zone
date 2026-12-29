package docker

// Audit #78: ownership, bind validation, resource clamps, log cap.

import (
	"strings"
	"testing"
)

func TestOwnedBy78(t *testing.T) {
	spec := Spec{ServerID: "app-1"}
	cases := []struct {
		info ContainerInfo
		want bool
	}{
		// Labelled for this app: ours.
		{ContainerInfo{Name: "oz-app1-main", Labels: map[string]string{"omeluvo.zone/server-id": "app-1"}}, true},
		// Labelled for another app: never remove/adopt.
		{ContainerInfo{Name: "oz-app1-main", Labels: map[string]string{"omeluvo.zone/server-id": "app-2"}}, false},
		// Unlabelled legacy with our deterministic name: recreate ok.
		{ContainerInfo{Name: "oz-app1-main"}, true},
		// Unlabelled, different name: not ours.
		{ContainerInfo{Name: "something-else"}, false},
	}
	for i, tc := range cases {
		if got := OwnedBy(tc.info, spec, "oz-app1-main"); got != tc.want {
			t.Errorf("case %d: OwnedBy = %v, want %v", i, got, tc.want)
		}
	}
	proxy := Spec{}
	if !OwnedBy(ContainerInfo{Name: "oz-proxy", Labels: map[string]string{"omeluvo.zone/proxy": "true"}}, proxy, "oz-proxy") {
		t.Error("labelled proxy must be owned")
	}
	if OwnedBy(ContainerInfo{Name: "oz-proxy", Labels: map[string]string{"omeluvo.zone/server-id": "app-9"}}, proxy, "oz-proxy") {
		t.Error("app-labelled container must not be adopted as proxy")
	}
}

func TestValidateBind78(t *testing.T) {
	good := []VolumeBind{{Volume: "oz-abc-data", Mount: "/data"}, {Volume: "oz-proxy-config", Mount: "/config"}}
	for _, v := range good {
		if err := ValidateBind(v); err != nil {
			t.Errorf("bind %+v rejected: %v", v, err)
		}
	}
	bad := []VolumeBind{
		{Volume: "../etc", Mount: "/data"},
		{Volume: "oz-data", Mount: "relative"},
		{Volume: "oz-data", Mount: "/data:rw,shared"},
		{Volume: "oz-data", Mount: "/../etc"},
		{Volume: "", Mount: "/data"},
		{Volume: "oz data", Mount: "/data"},
	}
	for _, v := range bad {
		if err := ValidateBind(v); err == nil {
			t.Errorf("bind %+v accepted", v)
		}
	}
}

func TestCreatePayloadResourceClamps78(t *testing.T) {
	host := func(spec Spec) map[string]any {
		return CreatePayload(spec)["HostConfig"].(map[string]any)
	}
	h := host(Spec{ServerID: "a", Image: "x", MemoryMB: 0, CPULimit: 0})
	if h["Memory"] != int64(512)*1024*1024 {
		t.Errorf("zero memory not defaulted: %v", h["Memory"])
	}
	if h["NanoCpus"] != int64(100)*10_000_000 {
		t.Errorf("zero cpu not defaulted: %v", h["NanoCpus"])
	}
	h = host(Spec{ServerID: "a", Image: "x", MemoryMB: -5, CPULimit: -1})
	if h["Memory"].(int64) <= 0 || h["NanoCpus"].(int64) <= 0 {
		t.Errorf("negative limits not clamped: %v %v", h["Memory"], h["NanoCpus"])
	}
	h = host(Spec{ServerID: "a", Image: "x", MemoryMB: 1024, CPULimit: 200})
	if h["Memory"] != int64(1024)*1024*1024 || h["NanoCpus"] != int64(200)*10_000_000 {
		t.Errorf("explicit limits changed: %v %v", h["Memory"], h["NanoCpus"])
	}
}

func TestDemuxLogsLineCap78(t *testing.T) {
	var lines []string
	long := strings.Repeat("x", 200<<10) // 200 KiB single line, plain stream
	input := long + "\nshort\n" + strings.Repeat("y", 1000)
	// Plain-text path needs a first chunk that is not a frame header.
	if err := demuxLogs(strings.NewReader(input), func(l string) { lines = append(lines, l) }); err != nil {
		t.Fatal(err)
	}
	if len(lines) != 3 {
		t.Fatalf("lines = %d: %q...", len(lines), lines)
	}
	if len(lines[0]) > maxLogLineBytes+32 || !strings.HasSuffix(lines[0], "[truncated]") {
		t.Fatalf("overlong line not capped: %d bytes", len(lines[0]))
	}
	if lines[1] != "short" {
		t.Fatalf("line after overlong = %q", lines[1])
	}
	if len(lines[2]) != 1000 {
		t.Fatalf("trailing partial line = %d bytes", len(lines[2]))
	}
}
