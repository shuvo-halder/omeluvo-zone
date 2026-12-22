package store

import "testing"

func TestSeedCatalog(t *testing.T) {
	st := NewMemoryStore()
	catalog := st.ListTemplates()
	want := []string{"wordpress", "n8n", "nextcloud", "ghost", "uptime-kuma",
		"static-site", "node-app", "mysql", "postgresql", "redis"}
	if len(catalog) != len(want) {
		t.Fatalf("catalog size=%d want %d (%v)", len(catalog), len(want), catalog)
	}
	bySlug := map[string]Template{}
	for _, tpl := range catalog {
		bySlug[tpl.Slug] = tpl
		if !tpl.Active || len(tpl.Stack.Services) == 0 {
			t.Fatalf("catalog entry %s inactive or empty stack", tpl.Slug)
		}
		main, ok := tpl.Stack.MainService()
		if !ok || main.ContainerPort != tpl.DefaultPort {
			t.Fatalf("%s main service port mismatch: %+v vs %d", tpl.Slug, main, tpl.DefaultPort)
		}
	}
	for _, slug := range want {
		if _, ok := bySlug[slug]; !ok {
			t.Fatalf("catalog missing %s", slug)
		}
	}
	// WordPress is a 2-service stack with generated DB secrets.
	wp := bySlug["wordpress"]
	if len(wp.Stack.Services) != 2 || len(wp.GeneratedSecretKeys()) != 2 {
		t.Fatalf("wordpress stack/secrets wrong: %+v", wp)
	}
	// Minecraft + custom exist for resolution but are not in the catalog.
	if mc, ok := st.TemplateBySlug("minecraft-java"); !ok || mc.Active {
		t.Fatalf("minecraft must resolve inactive: %+v %v", mc, ok)
	}
	if _, ok := bySlug["minecraft-java"]; ok {
		t.Fatal("minecraft leaked into catalog")
	}
	if _, ok := st.TemplateBySlug("custom-image"); !ok {
		t.Fatal("custom-image template missing")
	}
	// Databases are private-by-default category entries.
	for _, slug := range []string{"mysql", "postgresql", "redis"} {
		if bySlug[slug].Category != CategoryDatabase || len(bySlug[slug].GeneratedSecretKeys()) == 0 {
			t.Fatalf("%s must be database with generated secret", slug)
		}
	}
}

func TestMemoryDomains(t *testing.T) {
	st := NewMemoryStore()
	d := Domain{ID: "d1", ServerID: "s1", NodeID: "n1", Hostname: "app.example.com", Status: DomainStatusPending}
	if err := st.CreateDomain(d); err != nil {
		t.Fatal(err)
	}
	d2 := d
	d2.ID, d2.ServerID = "d2", "s2"
	if err := st.CreateDomain(d2); err != ErrDomainTaken {
		t.Fatalf("duplicate domain on node: %v", err)
	}
	if err := st.SetDomainStatus("n1", "app.example.com", DomainStatusActive); err != nil {
		t.Fatal(err)
	}
	if got := st.ListDomainsByNode("n1"); len(got) != 1 || got[0].Status != DomainStatusActive {
		t.Fatalf("domains by node: %+v", got)
	}
	if err := st.DeleteDomain("s1", "app.example.com"); err != nil {
		t.Fatal(err)
	}
	if len(st.ListDomainsByServer("s1")) != 0 {
		t.Fatal("domain not deleted")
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
