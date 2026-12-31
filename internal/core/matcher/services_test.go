package matcher

import "testing"

func TestOptionalServiceRouting(t *testing.T) {
	for key, hosts := range map[string][]string{
		"enable_mods":      {"modrinth.com", "curseforge.com", "nexusmods.com"},
		"enable_packages":  {"nuget.org", "rubygems.org", "packagist.org", "pub.dev"},
		"enable_inference": {"api.cohere.com", "api.fireworks.ai", "api.cerebras.ai"},
	} {
		t.Run(key, func(t *testing.T) {
			m := NewMatcher()
			for _, host := range hosts {
				mustMatch(t, m, host, ActionDirect)
				m.SetRuleEnabled(key, true)
				mustMatchClient(t, m, host, []string{key}, ActionProxy)
				mustMatchClient(t, m, "assets."+host, []string{key}, ActionProxy)
				mustMatchClient(t, m, host, []string{"enable_riot"}, ActionDirect)
				mustMatch(t, m, "unrelated-"+host, ActionDirect)
				m.SetRuleEnabled(key, false)
				mustMatch(t, m, host, ActionDirect)
			}
		})
	}
}

func TestGameRuleRemovalRestoresDownloadVeto(t *testing.T) {
	m := NewMatcher()
	m.SetGameRules([]string{"steamcontent.com"}, nil, nil)
	mustMatch(t, m, "steamcontent.com", ActionProxy)
	m.SetGameRules(nil, nil, nil)
	if got := mustMatch(t, m, "steamcontent.com", ActionDirect); got != RuleDownloads {
		t.Fatalf("download rule after removal = %q", got)
	}
}
