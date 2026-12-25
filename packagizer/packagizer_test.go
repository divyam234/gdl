package packagizer

import "testing"

func TestPackagizer_MatchAndCaptureSubstitution(t *testing.T) {
	svc := NewService()
	extractTrue := true
	_, err := svc.Save(Rule{
		ID:              "iso-rule",
		Name:            "Linux ISOs",
		Enabled:         true,
		Priority:        10,
		URLPattern:      `mirrors\.example\.com/([^/]+)/`,
		FilenamePattern: `\.iso$`,
		MinSize:         1024,
		SetDir:          "/downloads/isos/$1",
		SetPackageName:  "ISO-$1",
		SetCategory:     "ISOs",
		SetSplit:        16,
		AutoExtract:     &extractTrue,
	})
	if err != nil {
		t.Fatalf("Save: %v", err)
	}

	out := svc.Apply(Input{
		URL:      "https://mirrors.example.com/archlinux/archlinux-2026.iso",
		Filename: "archlinux-2026.iso",
		Size:     500 * 1024 * 1024,
	})
	if out.Dir != "/downloads/isos/archlinux" {
		t.Fatalf("expected dir /downloads/isos/archlinux, got %q", out.Dir)
	}
	if out.PackageName != "ISO-archlinux" {
		t.Fatalf("expected package ISO-archlinux, got %q", out.PackageName)
	}
	if out.Category != "ISOs" || out.Split != 16 || out.AutoExtract == nil || !*out.AutoExtract {
		t.Fatalf("unexpected rule output: %+v", out)
	}
	if len(out.MatchedRules) != 1 || out.MatchedRules[0] != "iso-rule" {
		t.Fatalf("expected matched rule iso-rule, got %v", out.MatchedRules)
	}

	// Below MinSize should not match.
	small := svc.Apply(Input{
		URL:      "https://mirrors.example.com/archlinux/tiny.iso",
		Filename: "tiny.iso",
		Size:     512,
	})
	if len(small.MatchedRules) != 0 {
		t.Fatalf("expected no match for tiny file, got %v", small.MatchedRules)
	}
}

func TestPackagizer_OptionsPersistenceRoundTrip(t *testing.T) {
	svc := NewService()
	r1, err := svc.Save(Rule{Name: "R1", Enabled: true, Priority: 5, FilenamePattern: `\.zip$`, SetCategory: "Compressed"})
	if err != nil {
		t.Fatalf("Save R1: %v", err)
	}
	opts := svc.SaveToOptions()

	svc2 := NewService()
	svc2.LoadFromOptions(opts)
	list := svc2.List()
	if len(list) != 1 || list[0].ID != r1.ID || list[0].SetCategory != "Compressed" {
		t.Fatalf("unexpected reloaded rules: %+v", list)
	}
	if !svc2.Delete(r1.ID) || len(svc2.List()) != 0 {
		t.Fatalf("expected rule deletion to succeed")
	}
}
