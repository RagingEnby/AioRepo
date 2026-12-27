package aiorepo

import (
	"strings"
)

// maxVersions caps the versions kept per app to keep the output small.
const maxVersions = 10

// mergeApps picks one app per bundle ID across all usable sources, once for
// the main repo and once for the spam repo. Copies that match spam compete
// only with each other, so a modded copy cannot push the clean app out of the
// main repo. A bundle ID with both kinds of copy is in both results.
//
// Sources are visited in result order (tier, then URL), and a later copy
// replaces the current pick when:
//   - its tier is the same and it has real dates where the pick has only
//     first-seen dates (Scarlet), or
//   - its tier is the same, both or neither have real dates, and its newest
//     version is newer, or
//   - its tier is higher, its newest version is newer, and the developer
//     name matches, so a low-trust source can update an app but not take it
//     over.
//
// The pick then gains the versions of every other copy by the same
// developer, so users can roll back to builds that only one mirror still
// lists. Apps matching block are dropped.
func mergeApps(results []*sourceResult, block, spam ruleSet) (mainApps, spamApps []*App) {
	type key struct {
		bundleID string
		spam     bool
	}
	type group struct {
		pick   *App
		copies []*App
	}
	groups := map[key]*group{}
	var order []key
	for _, r := range results {
		if !r.usable() {
			continue
		}
		for _, app := range r.Parsed.Apps {
			if len(app.Versions) == 0 || app.isPAL {
				continue
			}
			app.sourceName = r.Parsed.Name
			app.tier = r.Tier
			if block.match(app) {
				continue
			}
			k := key{app.BundleIdentifier, spam.match(app)}
			g, ok := groups[k]
			if !ok {
				groups[k] = &group{pick: app, copies: []*App{app}}
				order = append(order, k)
				continue
			}
			g.copies = append(g.copies, app)
			if replaces(app, g.pick) {
				g.pick = app
			}
		}
	}

	for _, k := range order {
		g := groups[k]
		app := g.pick
		for _, c := range g.copies {
			if c != app && sameDeveloper(c, app) {
				app.Versions = append(app.Versions, c.Versions...)
			}
		}
		app.Versions = dedupeVersions(app.Versions)
		if len(app.Versions) > maxVersions {
			app.Versions = app.Versions[:maxVersions]
		}
		app.syncLegacy()
		if k.spam {
			spamApps = append(spamApps, app)
		} else {
			mainApps = append(mainApps, app)
		}
	}
	return mainApps, spamApps
}

func replaces(c, cur *App) bool {
	switch {
	case c.tier == cur.tier && c.undated != cur.undated:
		// A real date beats a first-seen date at the same tier.
		return !c.undated
	case c.tier == cur.tier:
		return c.lastUpdated().After(cur.lastUpdated())
	default:
		return c.lastUpdated().After(cur.lastUpdated()) && sameDeveloper(c, cur)
	}
}

func sameDeveloper(a, b *App) bool {
	return !strings.EqualFold(a.DeveloperName, "unknown") && strings.EqualFold(a.DeveloperName, b.DeveloperName)
}

// syncLegacy copies the newest version into the legacy app-level fields.
func (a *App) syncLegacy() {
	if len(a.Versions) == 0 {
		return
	}
	latest := a.Versions[0]
	a.Version = latest.Version
	a.VersionDate = latest.Date
	a.VersionDescription = latest.LocalizedDescription
	a.DownloadURL = latest.DownloadURL
	a.Size = latest.Size
}

// attribute appends the source name to the description, so users can see
// where an app came from before they install it.
func (a *App) attribute() {
	a.LocalizedDescription += "\n\nSource: " + a.sourceName
}
