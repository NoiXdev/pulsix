package statuspages

import (
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"
)

func TestValidateSlug(t *testing.T) {
	for slug, ok := range map[string]bool{
		"acme":                   true,
		"acme-status":            true,
		"a1b":                    true,
		"abc":                    true,
		strings.Repeat("a", 40):  true,
		strings.Repeat("a", 41):  false,
		"ab":                     false,
		"1acme":                  false,
		"-acme":                  false,
		"acme-":                  false,
		"Acme":                   false,
		"ac_me":                  false,
		"acme.status":            false,
		"äcme":                   false,
		"":                       false,
		"www":                    false,
		"api":                    false,
		"status":                 false,
		"admin":                  false,
		"app":                    false,
		"mail":                   false,
		"mailer":                 true,
		"api-docs":               true,
		"status-" + "page-x1234": true,
		// The reserved IDNA form (fix round 1, finding 3): an A-label
		// could render as a homograph in the host-name address.
		"xn--pypal-4ve": false,
		"ab--cd":        false,
		"abc--d":        true,
		"a-b-c":         true,
	} {
		err := ValidateSlug(slug)
		if ok && err != nil {
			t.Errorf("ValidateSlug(%q) = %v, want ok", slug, err)
		}
		if !ok && !errors.Is(err, ErrInvalidInput) {
			t.Errorf("ValidateSlug(%q) = %v, want ErrInvalidInput", slug, err)
		}
	}
}

func TestValidateText(t *testing.T) {
	cases := map[string]struct {
		in   string
		ok   bool
		need bool
	}{
		"plain":           {"Website", true, true},
		"empty required":  {"   ", false, true},
		"empty optional":  {"", true, false},
		"too long":        {strings.Repeat("x", 101), false, true},
		"umlaut":          {"Übersicht", true, true},
		"control":         {"a\tb", false, true},
		"newline":         {"a\nb", false, true},
		"bidi override":   {"abc\u202edef", false, true},
		"zero width":      {"a\u200bb", false, true},
		"private use":     {"a\ue000b", false, true},
		"exactly hundred": {strings.Repeat("ü", 100), true, true},
	}
	for name, c := range cases {
		msg := checkText("name", strings.TrimSpace(c.in), c.need, 100)
		if c.ok != (msg == "") {
			t.Errorf("%s: checkText(%q) = %q, want ok=%v", name, c.in, msg, c.ok)
		}
	}
}

func TestNormalizePage(t *testing.T) {
	p, err := normalizePage(PageInput{Name: "  Acme  ", Slug: "acme"})
	if err != nil {
		t.Fatal(err)
	}
	if p.Name != "Acme" || p.Language != "en" || p.Timezone != "UTC" {
		t.Fatalf("defaults = %+v", p)
	}
	for name, in := range map[string]PageInput{
		"language":    {Name: "A", Slug: "acme", Language: "fr"},
		"timezone":    {Name: "A", Slug: "acme", Timezone: "Mars/Olympus"},
		"local tz":    {Name: "A", Slug: "acme", Timezone: "Local"},
		"slug":        {Name: "A", Slug: "x"},
		"name":        {Name: "", Slug: "acme"},
		"description": {Name: "A", Slug: "acme", Description: strings.Repeat("d", 501)},
	} {
		if _, err := normalizePage(in); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("%s: err = %v, want ErrInvalidInput", name, err)
		}
	}
	p, err = normalizePage(PageInput{Name: "A", Slug: "acme", Language: "de", Timezone: "Europe/Berlin", Description: "line one\nline two"})
	if err != nil || p.Timezone != "Europe/Berlin" || p.Language != "de" {
		t.Fatalf("page = %+v, %v", p, err)
	}
}

func TestNormalizeComponentShapes(t *testing.T) {
	host, group := uuid.New(), uuid.New()
	for name, c := range map[string]struct {
		in Target
		ok bool
	}{
		"host":              {Target{Kind: TargetHost, HostID: host, GroupID: group, CheckKey: "x"}, true},
		"host without id":   {Target{Kind: TargetHost}, false},
		"group":             {Target{Kind: TargetGroup, GroupID: group, HostID: host}, true},
		"group without id":  {Target{Kind: TargetGroup}, false},
		"check":             {Target{Kind: TargetCheck, HostID: host, CheckKey: "disk", Item: "/"}, true},
		"check all items":   {Target{Kind: TargetCheck, HostID: host, CheckKey: "disk"}, true},
		"check without key": {Target{Kind: TargetCheck, HostID: host}, false},
		"check long key":    {Target{Kind: TargetCheck, HostID: host, CheckKey: strings.Repeat("k", 101)}, false},
		"check long item":   {Target{Kind: TargetCheck, HostID: host, CheckKey: "disk", Item: strings.Repeat("i", 501)}, false},
		"check control key": {Target{Kind: TargetCheck, HostID: host, CheckKey: "di\nsk"}, false},
		"unknown kind":      {Target{Kind: "cluster", HostID: host}, false},
	} {
		out, err := normalizeComponent(ComponentInput{DisplayName: "Web", Target: c.in})
		if c.ok != (err == nil) {
			t.Errorf("%s: err = %v, want ok=%v", name, err, c.ok)
			continue
		}
		if err != nil {
			continue
		}
		// The ids a kind does not use are cleared, so the stored row has
		// exactly the shape the table's CHECK allows.
		switch out.Target.Kind {
		case TargetHost:
			if out.Target.GroupID != uuid.Nil || out.Target.CheckKey != "" || out.Target.Item != "" {
				t.Errorf("%s: target = %+v", name, out.Target)
			}
		case TargetGroup:
			if out.Target.HostID != uuid.Nil || out.Target.CheckKey != "" {
				t.Errorf("%s: target = %+v", name, out.Target)
			}
		}
	}
	if _, err := normalizeComponent(ComponentInput{DisplayName: " ", Target: Target{Kind: TargetHost, HostID: host}}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("empty display name: %v", err)
	}
	if _, err := normalizeComponent(ComponentInput{DisplayName: "Web", Description: strings.Repeat("d", 201), Target: Target{Kind: TargetHost, HostID: host}}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("long description: %v", err)
	}
}
