package cfsync

import (
	"strings"
	"testing"
)

func TestParseCommentFormat(t *testing.T) {
	bad := map[string]string{
		"{service} @ server":   "must contain {instance}",
		"{nope} {instance}":    "unknown placeholder {nope}",
		"{instance} {service":  "unclosed '{'",
		"{instance} service}":  "unmatched '}'",
		"{instance} {Service}": "unknown placeholder {Service}",
	}
	for format, want := range bad {
		if _, err := parseCommentFormat(format, "astro"); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: got error %v, want %q", format, err, want)
		}
	}

	cf, err := parseCommentFormat("", "astro")
	if err != nil {
		t.Fatal(err)
	}
	if got := cf.render(map[string]string{"instance": "astro"}); got != ownerComment("astro") {
		t.Errorf("default format renders %q, want the upstream marker %q", got, ownerComment("astro"))
	}
}

func TestCommentFormatOwns(t *testing.T) {
	cf, err := parseCommentFormat("{service} @ {instance}", "astro")
	if err != nil {
		t.Fatal(err)
	}
	if got := cf.render(map[string]string{"service": "i", "instance": "astro"}); got != "i @ astro" {
		t.Fatalf("render = %q", got)
	}
	for comment, want := range map[string]bool{
		"i @ astro":         true,
		"two,svc @ astro":   true,
		" @ astro":          true,
		"i @ other":         false,
		"i @ astro2":        false,
		"i @ astro (by me)": false,
		"":                  false,
	} {
		if got := cf.owns(comment, "i.example.com"); got != want {
			t.Errorf("owns(%q) = %t, want %t", comment, got, want)
		}
	}

	// Regexp metacharacters in the format and the instance are literal.
	cf, err = parseCommentFormat("[{instance}] (*)", "a.b")
	if err != nil {
		t.Fatal(err)
	}
	if !cf.owns("[a.b] (*)", "x") || cf.owns("[axb] (*)", "x") {
		t.Error("metacharacters were not matched literally")
	}

	// {host} must be the record's own name.
	cf, err = parseCommentFormat("{host} via {instance}", "astro")
	if err != nil {
		t.Fatal(err)
	}
	if !cf.owns("App.example.com via astro", "app.example.com") || cf.owns("other.example.com via astro", "app.example.com") {
		t.Error("{host} was not compared with the record name")
	}
}

func customComment(c *Config) {
	c.Cloudflare.InstanceID = "astro"
	c.Cloudflare.Comment = "{service} @ {instance}"
}

func withServices(targets []target, services ...string) []target {
	for i := range targets {
		targets[i].Services = services
	}
	return targets
}

func TestPlanCustomComment(t *testing.T) {
	records := func(rs ...dnsRecord) map[string][]dnsRecord { return map[string][]dnsRecord{"z1": rs} }
	cname := func(name, comment string) dnsRecord {
		r := ownedCNAME(name)
		r.Comment = comment
		return r
	}

	t.Run("new record gets the rendered comment", func(t *testing.T) {
		res, got := runTunnelPlan(t, customComment, planInput{Targets: withServices(tunnelTargets("i.example.com"), "i")})
		expect(t, got, "create i.example.com "+testTarget)
		if c := res.Actions[0].Record.Comment; c != "i @ astro" {
			t.Errorf("comment = %q", c)
		}
	})

	t.Run("record in the format is in sync", func(t *testing.T) {
		_, got := runTunnelPlan(t, customComment, planInput{Targets: withServices(tunnelTargets("i.example.com"), "i"),
			Records: records(cname("i.example.com", "i @ astro"))})
		expect(t, got)
	})

	t.Run("a renamed service rewrites the comment", func(t *testing.T) {
		res, got := runTunnelPlan(t, customComment, planInput{Targets: withServices(tunnelTargets("i.example.com"), "uploads"),
			Records: records(cname("i.example.com", "i @ astro"))})
		expect(t, got, "update i.example.com "+testTarget)
		if d := res.Actions[0].describe(); !strings.Contains(d, `comment "i @ astro" -> "uploads @ astro"`) {
			t.Errorf("describe = %q", d)
		}
	})

	t.Run("records with the default marker stay owned and are rewritten", func(t *testing.T) {
		res, got := runTunnelPlan(t, customComment, planInput{Targets: withServices(tunnelTargets("i.example.com"), "i"),
			Records: records(cname("i.example.com", ownerComment("astro")))})
		expect(t, got, "update i.example.com "+testTarget)
		if c := res.Actions[0].Record.Comment; c != "i @ astro" {
			t.Errorf("comment = %q", c)
		}
	})

	t.Run("another instance's record is foreign", func(t *testing.T) {
		_, got := runTunnelPlan(t, customComment, planInput{Targets: withServices(tunnelTargets("i.example.com"), "i"),
			Records: records(cname("i.example.com", "i @ other"))})
		expect(t, got, "skip i.example.com: foreign CNAME record exists (-> "+testTarget+"); set adopt: true to take it over")
	})

	t.Run("owned records in the format are pruned", func(t *testing.T) {
		_, got := runTunnelPlan(t, customComment, planInput{Discovered: 1, Targets: withServices(tunnelTargets("i.example.com"), "i"),
			Records: records(cname("i.example.com", "i @ astro"), cname("gone.example.com", "gone @ astro"), cname("hand.example.com", "my notes"))})
		expect(t, got, "pending-delete gone.example.com "+testTarget)
	})

	t.Run("a comment over Cloudflare's limit skips the host", func(t *testing.T) {
		long := strings.Repeat("s", 95)
		_, got := runTunnelPlan(t, customComment, planInput{Targets: withServices(tunnelTargets("i.example.com"), long)})
		if len(got) != 1 || !strings.HasPrefix(got[0], "skip i.example.com: comment ") || !strings.Contains(got[0], "longer than Cloudflare's 100 characters") {
			t.Errorf("actions = %v", got)
		}
	})
}

func TestCollectHostsServices(t *testing.T) {
	s := mustSettings(t, testConfig())
	routers := []router{
		{Name: "external-i@docker", Provider: "docker", Service: "i", Status: "enabled", Rule: "Host(`i.example.com`)"},
		{Name: "internal-i@docker", Provider: "docker", Service: "i", Status: "enabled", Rule: "Host(`i.example.com`)"},
		{Name: "extra@file", Provider: "file", Service: "files@file", Status: "enabled", Rule: "Host(`i.example.com`)"},
	}
	hosts, _ := collectHosts(routers, s)
	if len(hosts) != 1 {
		t.Fatalf("hosts = %v", hosts)
	}
	if got := strings.Join(hosts[0].Services, ","); got != "files,i" {
		t.Errorf("services = %q", got)
	}
	if got := strings.Join(hosts[0].Providers, ","); got != "docker,file" {
		t.Errorf("providers = %q", got)
	}
	targets := resolveTargets(hosts, s)
	v := commentValues(targets[0], "astro")
	if v["service"] != "files,i" || v["provider"] != "docker,file" || v["router"] != "external-i@docker,extra@file,internal-i@docker" {
		t.Errorf("comment values = %v", v)
	}
}

func TestConfigRejectsBadComment(t *testing.T) {
	c := testConfig()
	c.Cloudflare.Comment = "{service} @ astro"
	if _, err := c.validate(); err == nil || !strings.Contains(err.Error(), "cloudflare.comment") {
		t.Errorf("validate() error = %v", err)
	}
}
