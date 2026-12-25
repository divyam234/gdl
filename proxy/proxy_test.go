package proxy

import "testing"

func TestProxyPoolRoutingRotationAndFailover(t *testing.T) {
	pool := NewPool()

	p1, err := pool.Save(Entry{
		Name:     "Default A",
		URL:      "http://10.0.0.1:8080",
		Username: "u1",
		Password: "secret",
		Enabled:  true,
	})
	if err != nil {
		t.Fatalf("Save p1: %v", err)
	}
	p2, err := pool.Save(Entry{
		Name:    "Default B",
		URL:     "socks5://10.0.0.2:1080",
		Enabled: true,
	})
	if err != nil {
		t.Fatalf("Save p2: %v", err)
	}
	pMega, err := pool.Save(Entry{
		Name:    "Mega Proxy",
		URL:     "http://10.0.0.9:3128",
		Domains: []string{"*.mega.nz"},
		Enabled: true,
	})
	if err != nil {
		t.Fatalf("Save pMega: %v", err)
	}

	// Domain-specific match
	got, ok := pool.Select("https://cdn.mega.nz/file/abc")
	if !ok || got.ID != pMega.ID {
		t.Fatalf("expected Mega proxy, got %+v ok=%v", got, ok)
	}

	// Round-robin on default pool
	a, _ := pool.Select("https://example.org/file.bin")
	b, _ := pool.Select("https://example.org/file.bin")
	if a.ID == b.ID {
		t.Fatalf("expected round-robin alternation, got %s twice", a.ID)
	}

	// Failover: mark p1 unhealthy
	for i := 0; i < UnhealthyThreshold; i++ {
		pool.ReportFailure(p1.ID)
	}
	for i := 0; i < 4; i++ {
		c, ok := pool.Select("https://example.org/file.bin")
		if !ok || c.ID != p2.ID {
			t.Fatalf("expected failover to p2, got %+v", c)
		}
	}

	// Password masking & preservation on update
	masked := pool.ListMasked()
	if masked[0].Password != MaskedPassword {
		t.Fatalf("expected masked password, got %q", masked[0].Password)
	}
	p1Edit := masked[0]
	p1Edit.Name = "Default A Renamed"
	saved, err := pool.Save(p1Edit)
	if err != nil {
		t.Fatalf("Save masked edit: %v", err)
	}
	if saved.Password != "secret" {
		t.Fatalf("expected original password preserved, got %q", saved.Password)
	}
	if eff := EffectiveURL(saved); eff != "http://u1:secret@10.0.0.1:8080" {
		t.Fatalf("unexpected EffectiveURL: %q", eff)
	}

	// Options persistence round-trip
	opts := pool.SaveToOptions()
	pool2 := NewPool()
	pool2.LoadFromOptions(opts)
	if len(pool2.List()) != 3 {
		t.Fatalf("expected 3 proxies after reload, got %d", len(pool2.List()))
	}
	if !pool2.Delete(p2.ID) || len(pool2.List()) != 2 {
		t.Fatalf("expected delete to leave 2 proxies")
	}
}
