package game

import (
	"encoding/json"
	"slices"
	"strings"

	bolt "go.etcd.io/bbolt"
)

// Only these exact shipped defaults changed between 2.8.0 and 2.8.2.
// A shared hostname may still belong to another game, so scope by profile.
var previousDefaults = map[string]PolicyAction{
	"cs2/content1.steampowered.com":           PolicyDirect,
	"cs2/content2.steampowered.com":           PolicyDirect,
	"cs2/coordinator.counter-strike.net":      PolicyProxy,
	"cs2/counterstrike.net":                   PolicyProxy,
	"cs2/csgo-servers.valvesoftware.com":      PolicyProxy,
	"cs2/faceit-cdn.net":                      PolicyProxy,
	"cs2/faceit.com":                          PolicyProxy,
	"cs2/faceit.net":                          PolicyProxy,
	"cs2/faceitcdn.net":                       PolicyProxy,
	"cs2/faceitstatic.com":                    PolicyProxy,
	"cs2/relay.valvesoftware.com":             PolicyProxy,
	"cs2/stats.steampowered.com":              PolicyDirect,
	"cs2/steamcommunity-a.akamaihd.net":       PolicyDirect,
	"cs2/storage.googleapis.com":              PolicyProxy,
	"cs2/ugc.steamusercontent.com":            PolicyProxy,
	"deadlock/akamaihd.net":                   PolicyDirect,
	"deadlock/beta.playdeadlock.com":          PolicyProxy,
	"deadlock/beta.valve.org":                 PolicyProxy,
	"deadlock/preview.playdeadlock.com":       PolicyProxy,
	"deadlock/project8.com":                   PolicyProxy,
	"deadlock/steamserver.net":                PolicyDirect,
	"deadlock/storage.googleapis.com":         PolicyProxy,
	"deadlock/ugc.steamusercontent.com":       PolicyProxy,
	"fc26/download.origin.com":                PolicyDirect,
	"fc26/eaassets-a.akamaihd.net":            PolicyDirect,
	"fc26/eadp-sdk.ea.com":                    PolicyProxy,
	"fc26/eafc.com":                           PolicyProxy,
	"fc26/fc24-matchmaking.ea.com":            PolicyProxy,
	"fc26/fc25-matchmaking.ea.com":            PolicyProxy,
	"fc26/fc26-matchmaking.ea.com":            PolicyProxy,
	"fc26/fifa-server.ea.com":                 PolicyProxy,
	"fc26/identity.ea.com":                    PolicyProxy,
	"fc26/nucleus.ea.com":                     PolicyProxy,
	"fc26/pin-dragon.ea.com":                  PolicyDirect,
	"fc26/pin-emitter.ea.com":                 PolicyDirect,
	"fc26/service-ea.net":                     PolicyProxy,
	"fc26/utas.external.s2.fut.ea.com":        PolicyProxy,
	"fc26/utas.external.s3.fut.ea.com":        PolicyProxy,
	"fc26/utas.fut.ea.com":                    PolicyProxy,
	"fc26/utas.mob.fut.ea.com":                PolicyProxy,
	"google_ai/developerprofiles.google.com":  PolicyProxy,
	"google_ai/googleantigravity.com":         PolicyProxy,
	"nintendo/beach.srv.nintendo.net":         PolicyProxy,
	"nintendo/dragons.srv.nintendo.net":       PolicyProxy,
	"nintendo/e-eshop.nintendo.net":           PolicyProxy,
	"nintendo/ecs.nintendo.net":               PolicyProxy,
	"nintendo/receive.nintendo.net":           PolicyProxy,
	"warthunder/api.warthunder.com":           PolicyProxy,
	"warthunder/auth.gaijin.net":              PolicyProxy,
	"warthunder/char-wt.gaijinent.com":        PolicyDirect,
	"warthunder/char.gaijinent.com":           PolicyDirect,
	"warthunder/cluster.warthunder.com":       PolicyProxy,
	"warthunder/content.warthunder.com":       PolicyDirect,
	"warthunder/distr.gaijinent.com":          PolicyDirect,
	"warthunder/game.warthunder.com":          PolicyProxy,
	"warthunder/log.gaijinent.com":            PolicyDirect,
	"warthunder/matcher-wt.gaijinent.com":     PolicyDirect,
	"warthunder/matcher.gaijinent.com":        PolicyDirect,
	"warthunder/matchmaker.warthunder.com":    PolicyProxy,
	"warthunder/matchmaking.warthunder.com":   PolicyProxy,
	"warthunder/public-configs.gaijinent.com": PolicyProxy,
	"warthunder/sso.gaijin.net":               PolicyProxy,
	"warthunder/stat.gaijinent.com":           PolicyDirect,
	"warthunder/telemetry.warthunder.com":     PolicyDirect,
	"warthunder/wt-matchmaking.gaijin.net":    PolicyProxy,
}

func untouchedSeed(record DomainRecord, id string, host string, old PolicyAction) bool {
	return record.CreatedBy == "seed" && record.GameID == id && record.Hostname == host &&
		record.Enabled && record.Policy == old && record.FirstSeen.Equal(record.UpdatedAt)
}

// Reconcile the stored profile and the secondary domain index in the same
// transaction. Preserve manual policies, disabled entries and learned records.
func refreshDefaults(p *GameProfile, seed GameProfile, domains *bolt.Bucket) (bool, error) {
	changed := false
	for host, d := range p.Domains {
		old, ok := previousDefaults[p.ID+"/"+host]
		if !ok || !untouchedSeed(d, p.ID, host, old) {
			continue
		}
		current, keep := seed.Domains[host]
		if keep {
			d.Policy = current.Policy
			d.Category = current.Category
			p.Domains[host] = d
		} else {
			delete(p.Domains, host)
		}
		changed = true
		key := []byte(host)
		if raw := domains.Get(key); raw != nil {
			var linked DomainRecord
			if err := json.Unmarshal(raw, &linked); err != nil {
				return false, err
			}
			if !untouchedSeed(linked, p.ID, host, old) {
				continue
			}
			if !keep {
				if err := domains.Delete(key); err != nil {
					return false, err
				}
			} else {
				linked.Policy = current.Policy
				linked.Category = current.Category
				if err := storeJSON(domains, key, linked); err != nil {
					return false, err
				}
			}
		}
	}
	if p.ID == "google_ai" && p.UpdatedAt.Equal(p.CreatedAt) {
		roots := p.DiscoverySettings.KnownRootDomains
		p.DiscoverySettings.KnownRootDomains = slices.DeleteFunc(roots, func(s string) bool { return s == "googleantigravity.com" })
		changed = changed || len(roots) != len(p.DiscoverySettings.KnownRootDomains)
	}
	return changed, nil
}

func storeJSON(b *bolt.Bucket, key []byte, obj any) error {
	data, err := json.Marshal(obj)
	if err != nil {
		return err
	}
	return b.Put(key, data)
}

func retirePlaceholderNodes(routes *bolt.Bucket) error {
	for _, slot := range DefaultSeedRouteNodes() {
		key := []byte(slot.ID)
		if raw := routes.Get(key); raw != nil {
			var node RouteNode
			if err := json.Unmarshal(raw, &node); err != nil {
				return err
			}
			if strings.EqualFold(node.Endpoint, slot.Region+".JozmozDNS.network") && node.Name == slot.Name && node.Port == 443 {
				if err := storeJSON(routes, key, slot); err != nil {
					return err
				}
			}
		}
	}
	return nil
}
