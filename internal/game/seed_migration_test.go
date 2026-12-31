package game

import (
	"testing"
	"time"
)

func TestUpgradeRetiresOnlyUnmodifiedSeeds(t *testing.T) {
	store, _ := setupTestStore(t)
	p, err := store.GetGameProfile("deadlock")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	for _, host := range []string{"akamaihd.net", "steamserver.net", "project8.com", "preview.playdeadlock.com", "beta.playdeadlock.com"} {
		record := DomainRecord{GameID: p.ID, Hostname: host, CreatedBy: "seed", Enabled: true, Policy: previousDefaults[p.ID+"/"+host], FirstSeen: now, UpdatedAt: now}
		switch host {
		case "project8.com":
			record.Enabled = false
		case "preview.playdeadlock.com":
			record.UpdatedAt = now.Add(time.Minute)
		case "beta.playdeadlock.com":
			record.CreatedBy = "admin"
		}
		p.Domains[host] = record
	}
	if err := store.SaveGameProfile(*p); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := store.InitSeeds(); err != nil {
			t.Fatal(err)
		}
		p, err = store.GetGameProfile("deadlock")
		if err != nil {
			t.Fatal(err)
		}
		for _, host := range []string{"akamaihd.net", "steamserver.net"} {
			if _, ok := p.Domains[host]; ok {
				t.Errorf("stale DIRECT domain %s survived upgrade", host)
			}
		}
		for _, host := range []string{"project8.com", "preview.playdeadlock.com", "beta.playdeadlock.com"} {
			if _, ok := p.Domains[host]; !ok {
				t.Errorf("lost customized domain %s", host)
			}
		}
	}
}
