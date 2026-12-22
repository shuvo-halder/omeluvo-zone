package store

import "testing"

func TestSeedTemplatesMinecraft(t *testing.T) {
	st := NewMemoryStore()
	tpl, ok := st.TemplateBySlug("minecraft-java")
	if !ok || tpl.DockerImage != "itzg/minecraft-server:latest" || tpl.DefaultPort != 25565 {
		t.Fatalf("unexpected minecraft template: %+v ok=%v", tpl, ok)
	}
	found := map[string]bool{}
	for _, v := range tpl.Variables {
		found[v.Key] = true
	}
	for _, key := range []string{"EULA", "TYPE", "VERSION", "MOTD"} {
		if !found[key] {
			t.Fatalf("template missing variable %s", key)
		}
	}
	if _, ok := st.TemplateByID(MinecraftTemplateID); !ok {
		t.Fatal("TemplateByID seed lookup failed")
	}
}

func TestMemoryServers(t *testing.T) {
	st := NewMemoryStore()
	srv := Server{ID: "s1", OwnerID: "u1", NodeID: "n1", Name: "mc", Status: ServerStatusInstalling, Port: 25565}
	if err := st.CreateServer(srv); err != nil {
		t.Fatal(err)
	}
	if st.CountServersByOwner("u1") != 1 || len(st.ListServersByOwner("u1")) != 1 {
		t.Fatal("count/list mismatch")
	}
	if !st.UsedPortsByNode("n1")[25565] {
		t.Fatal("used port not reported")
	}
	if err := st.UpdateServerState("s1", ServerStatusOnline, "abc123"); err != nil {
		t.Fatal(err)
	}
	got, _ := st.ServerByID("s1")
	if got.Status != ServerStatusOnline || got.ContainerID != "abc123" {
		t.Fatalf("state not updated: %+v", got)
	}
	if _, _, _, servers := st.Counts(); servers != 1 {
		t.Fatalf("Counts servers=%d want 1", servers)
	}
	if err := st.DeleteServer("s1"); err != nil {
		t.Fatal(err)
	}
	if _, ok := st.ServerByID("s1"); ok {
		t.Fatal("server still present after delete")
	}
}
