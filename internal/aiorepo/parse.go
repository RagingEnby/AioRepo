package aiorepo

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Input parsing. Third-party sources disagree on types (numbers for version
// strings, strings for sizes, several screenshot and permission layouts), so
// everything is read from generic JSON and converted to the strict output
// types in model.go. Bad apps and versions are skipped, not fatal.

var (
	errNoName = errors.New("source has no name")
	errNoApps = errors.New("source has no apps")
)

type object = map[string]any

// parser converts third-party sources. Version dates later than now are
// clamped to now, so no date in the output is in the future.
type parser struct {
	now time.Time
	// firstSeen gives a date for formats that have none (Scarlet). It may
	// be nil, in which case now is used.
	firstSeen func(bundleID, version string) time.Time
}

func newParser(now time.Time, firstSeen func(bundleID, version string) time.Time) *parser {
	return &parser{now: now.In(localTZ).Truncate(time.Second), firstSeen: firstSeen}
}

// ParsedSource is a third-party source after its apps were normalized.
type ParsedSource struct {
	Name string
	Apps []*App
	// Links holds other source URLs that this source mentions.
	Links []string
}

func (p *parser) parseSource(data []byte) (*ParsedSource, error) {
	data = bytes.TrimPrefix(data, []byte("\xEF\xBB\xBF"))
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var raw any
	if err := dec.Decode(&raw); err != nil {
		return nil, fmt.Errorf("decode json: %w", err)
	}
	obj, ok := raw.(object)
	if !ok {
		return nil, errors.New("source is not a json object")
	}
	var src *ParsedSource
	var err error
	// Some repos (AppTesters) publish one file in both formats. The AltStore
	// half has dates, so it wins.
	if meta, ok := obj["META"].(object); ok && !hasApps(obj) {
		src, err = p.parseScarlet(obj, meta)
	} else {
		src, err = p.parseAltSource(obj)
	}
	if err != nil {
		return nil, err
	}
	src.Links = sourceLinks(obj, data)
	return src, nil
}

func hasApps(obj object) bool {
	apps, _ := obj["apps"].([]any)
	return len(apps) > 0
}

func (p *parser) parseAltSource(obj object) (*ParsedSource, error) {
	name := str(obj["name"])
	if name == "" {
		return nil, errNoName
	}
	rawApps, _ := obj["apps"].([]any)
	if len(rawApps) == 0 {
		return nil, errNoApps
	}
	src := &ParsedSource{Name: name}
	for _, ra := range rawApps {
		ao, ok := ra.(object)
		if !ok {
			continue
		}
		if app := p.parseApp(ao); app != nil {
			src.Apps = append(src.Apps, app)
		}
	}
	return src, nil
}

// parseScarlet reads a Scarlet repo: a META object with repoName, and app
// lists under any other key. Scarlet apps have no dates, so each version is
// dated when this scraper first saw it.
func (p *parser) parseScarlet(obj, meta object) (*ParsedSource, error) {
	name := str(meta["repoName"])
	if name == "" {
		return nil, errNoName
	}
	src := &ParsedSource{Name: name}
	for _, k := range slices.Sorted(maps.Keys(obj)) {
		list, _ := obj[k].([]any)
		for _, item := range list {
			if o, ok := item.(object); ok {
				if app := p.parseScarletApp(o); app != nil {
					src.Apps = append(src.Apps, app)
				}
			}
		}
	}
	if len(src.Apps) == 0 {
		return nil, errNoApps
	}
	return src, nil
}

func (p *parser) parseScarletApp(o object) *App {
	name, bundleID, version := str(o["name"]), str(o["bundleID"]), str(o["version"])
	dl, ok := cleanURL(str(o["down"]))
	if name == "" || bundleID == "" || version == "" || !ok {
		return nil
	}
	date := p.now
	if p.firstSeen != nil {
		date = p.firstSeen(bundleID, version)
	}
	app := &App{
		undated:              true,
		Name:                 name,
		BundleIdentifier:     bundleID,
		DeveloperName:        str(o["dev"]),
		LocalizedDescription: str(o["description"]),
		// Scarlet categories ("Tweaked Apps") are not AltStore ones.
		// inferCategory picks one later.
		AppPermissions: &AppPermissions{Entitlements: []string{}, Privacy: map[string]string{}},
		Versions: []*Version{{
			Version:              version,
			Date:                 date.Format(time.RFC3339),
			LocalizedDescription: str(o["changelog"]),
			DownloadURL:          dl,
		}},
	}
	app.applyDefaults(o["icon"])
	app.Screenshots = parseScreenshots(o["screenshots"])
	app.syncLegacy()
	return app
}

var sourceLinkRe = regexp.MustCompile(`(?:altstore|sidestore)://source\?url=([^\s"'<>\\)\]]+)`)

// sourceLinks finds other sources that a source mentions: its sourceURL
// field and altstore:// or sidestore:// "add source" links anywhere in it.
func sourceLinks(obj object, data []byte) []string {
	seen := map[string]bool{}
	var out []string
	add := func(s string) {
		if u, ok := cleanURL(s); ok && !seen[u] {
			seen[u] = true
			out = append(out, u)
		}
	}
	add(str(obj["sourceURL"]))
	for _, m := range sourceLinkRe.FindAllSubmatch(data, -1) {
		raw := string(m[1])
		if dec, err := url.QueryUnescape(raw); err == nil {
			raw = dec
		}
		add(raw)
	}
	return out
}

// parseApp returns nil when the name or bundle ID is missing. The app may have
// no versions, so callers must skip those.
func (p *parser) parseApp(o object) *App {
	name := str(o["name"])
	bundleID := str(o["bundleIdentifier"])
	if name == "" || bundleID == "" {
		return nil
	}
	app := &App{
		Name:                 name,
		BundleIdentifier:     bundleID,
		DeveloperName:        str(o["developerName"]),
		Subtitle:             str(o["subtitle"]),
		LocalizedDescription: str(o["localizedDescription"]),
		Category:             strings.ToLower(str(o["category"])),
		TintColor:            tintColor(str(o["tintColor"])),
		Beta:                 o["beta"] == true,
		isPAL:                str(o["marketplaceID"]) != "",
	}
	app.applyDefaults(o["iconURL"])

	app.Screenshots = parseScreenshots(o["screenshots"])
	if app.Screenshots == nil {
		app.Screenshots = parseScreenshots(o["screenshotURLs"])
	}
	app.AppPermissions = parsePermissions(o["appPermissions"])
	app.Patreon = parsePatreon(o["patreon"])

	var versions []*Version
	// An empty versions array falls through to the legacy fields.
	if list, ok := o["versions"].([]any); ok && len(list) > 0 {
		for _, rv := range list {
			if vo, ok := rv.(object); ok {
				if v := p.parseVersion(vo, "date"); v != nil {
					versions = append(versions, v)
				}
			}
		}
	} else if v := p.parseVersion(o, "versionDate"); v != nil {
		// Legacy single-version layout with fields on the app itself, where
		// localizedDescription describes the app and not the version.
		v.LocalizedDescription = cmp.Or(str(o["versionDescription"]), v.LocalizedDescription)
		versions = append(versions, v)
	}
	app.Versions = dedupeVersions(versions)
	app.syncLegacy()
	return app
}

func (a *App) applyDefaults(icon any) {
	a.DeveloperName = cmp.Or(a.DeveloperName, "Unknown")
	a.LocalizedDescription = cmp.Or(a.LocalizedDescription, a.Name)
	u, _ := cleanURL(str(icon))
	a.IconURL = cmp.Or(u, iconURL)
}

func (p *parser) parseVersion(o object, dateKey string) *Version {
	version := str(o["version"])
	if version == "" {
		return nil
	}
	date, err := parseDate(o[dateKey])
	if err != nil {
		return nil
	}
	if date.After(p.now) {
		date = p.now
	}
	dl, ok := cleanURL(str(o["downloadURL"]))
	if !ok {
		return nil
	}
	size, _ := toInt64(o["size"])
	v := &Version{
		Version:              version,
		BuildVersion:         str(o["buildVersion"]),
		MarketingVersion:     str(o["marketingVersion"]),
		Date:                 date.Format(time.RFC3339),
		LocalizedDescription: str(o["localizedDescription"]),
		DownloadURL:          dl,
		Size:                 max(size, 0),
		MinOSVersion:         str(o["minOSVersion"]),
		MaxOSVersion:         str(o["maxOSVersion"]),
	}
	if sha := strings.ToLower(str(o["sha256"])); isHex(sha) && len(sha) == 64 {
		v.SHA256 = sha
	}
	return v
}

// dedupeVersions sorts newest first and keeps the newest entry for each
// version string.
func dedupeVersions(vs []*Version) []*Version {
	sort.SliceStable(vs, func(i, j int) bool { return versionTime(vs[i]).After(versionTime(vs[j])) })
	seen := make(map[string]bool, len(vs))
	out := vs[:0]
	for _, v := range vs {
		if seen[v.Version] {
			continue
		}
		seen[v.Version] = true
		out = append(out, v)
	}
	return out
}

func versionTime(v *Version) time.Time {
	t, _ := time.Parse(time.RFC3339, v.Date)
	return t
}

// lastUpdated is the date of the newest version. The app must have one.
func (a *App) lastUpdated() time.Time {
	return versionTime(a.Versions[0])
}

func parseScreenshots(v any) *Screenshots {
	var s Screenshots
	switch t := v.(type) {
	case []any:
		s.IPhone = screenshotList(t)
	case object:
		s.IPhone = screenshotList(t["iphone"])
		// AltStore and SideStore reject the whole source when an iPad
		// screenshot has no size.
		s.IPad = slices.DeleteFunc(screenshotList(t["ipad"]), func(s Screenshot) bool { return s.Width == 0 })
	}
	if len(s.IPhone) == 0 && len(s.IPad) == 0 {
		return nil
	}
	return &s
}

func screenshotList(v any) []Screenshot {
	list, _ := v.([]any)
	var out []Screenshot
	for _, item := range list {
		o, ok := item.(object)
		if !ok {
			o = object{"imageURL": item} // a bare URL string
		}
		u, ok := cleanURL(str(o["imageURL"]))
		if !ok {
			continue
		}
		shot := Screenshot{ImageURL: u}
		w, okW := toInt64(o["width"])
		h, okH := toInt64(o["height"])
		// AltStore stores dimensions as Int16. Keep them only as a valid pair.
		if okW && okH && w > 0 && h > 0 && w <= math.MaxInt16 && h <= math.MaxInt16 {
			shot.Width, shot.Height = int(w), int(h)
		}
		out = append(out, shot)
	}
	return out
}

func parsePermissions(v any) *AppPermissions {
	p := &AppPermissions{Entitlements: []string{}, Privacy: map[string]string{}}
	o, ok := v.(object)
	if !ok {
		return p
	}
	seen := map[string]bool{}
	addEnt := func(name string) {
		if name != "" && !seen[name] {
			seen[name] = true
			p.Entitlements = append(p.Entitlements, name)
		}
	}
	switch ents := o["entitlements"].(type) {
	case []any:
		for _, e := range ents {
			switch et := e.(type) {
			case string:
				addEnt(strings.TrimSpace(et))
			case object:
				addEnt(str(et["name"]))
			}
		}
	case object:
		for _, k := range slices.Sorted(maps.Keys(ents)) {
			addEnt(strings.TrimSpace(k))
		}
	}
	switch priv := o["privacy"].(type) {
	case object:
		for k, val := range priv {
			if k = strings.TrimSpace(k); k != "" {
				p.Privacy[k] = str(val)
			}
		}
	case []any:
		// Legacy layout: [{"name": "Camera", "usageDescription": "..."}].
		for _, e := range priv {
			eo, ok := e.(object)
			if !ok {
				continue
			}
			name := str(eo["name"])
			if name == "" {
				continue
			}
			if !strings.HasPrefix(name, "NS") {
				name = "NS" + name + "UsageDescription"
			}
			p.Privacy[name] = str(eo["usageDescription"])
		}
	}
	return p
}

func parsePatreon(v any) *Patreon {
	o, ok := v.(object)
	if !ok {
		return nil
	}
	p := &Patreon{
		Currency: str(o["currency"]),
		Benefit:  str(o["benefit"]),
		Hidden:   o["hidden"] == true,
	}
	pledge := str(o["pledge"])
	if strings.EqualFold(pledge, "custom") {
		p.Pledge = "custom"
	} else if f, err := strconv.ParseFloat(pledge, 64); err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) {
		// JSON has no NaN or Inf, so one would fail the whole update.
		p.Pledge = f
	}
	if tiers, ok := o["tiers"].([]any); ok {
		for _, t := range tiers {
			if s := str(t); s != "" {
				p.Tiers = append(p.Tiers, s)
			}
		}
	}
	return p
}

// str converts strings and numbers to a trimmed string. Anything else is "".
func str(v any) string {
	switch t := v.(type) {
	case string:
		return strings.TrimSpace(t)
	case json.Number:
		return t.String()
	}
	return ""
}

func toInt64(v any) (int64, bool) {
	s := str(v)
	if n, err := strconv.ParseInt(s, 10, 64); err == nil {
		return n, true
	}
	if f, err := strconv.ParseFloat(s, 64); err == nil && math.Abs(f) < math.MaxInt64 {
		return int64(f), true
	}
	return 0, false
}

func isHex(s string) bool {
	for _, c := range s {
		if !strings.ContainsRune("0123456789abcdefABCDEF", c) {
			return false
		}
	}
	return true
}

// tintColor returns a hex color that AltStore's UIColor(hexString:) accepts,
// or "" so the field is left out. A bad tint color fails the whole source.
func tintColor(s string) string {
	s = strings.TrimLeft(s, "#")
	if !isHex(s) {
		return ""
	}
	switch len(s) {
	case 3, 6:
		return "#" + strings.ToUpper(s)
	case 8:
		// ARGB. Drop alpha, since an 8-digit value can overflow AltStore's Int32 scan.
		return "#" + strings.ToUpper(s[2:])
	}
	return ""
}

// cleanURL returns an absolute http(s) URL with every character that Swift's
// URL(string:) rejects percent-encoded. ok is false when s is not usable.
func cleanURL(s string) (string, bool) {
	s = strings.TrimSpace(s)
	u, err := url.Parse(s)
	if err != nil {
		u, err = url.Parse(escapeLoose(s))
		if err != nil {
			return "", false
		}
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", false
	}
	if u.Host == "" || !isASCII(u.Host) {
		return "", false
	}
	u.RawQuery = escapeLoose(u.RawQuery)
	return u.String(), true
}

// escapeLoose percent-encodes bytes outside the URL-safe ASCII set and leaves
// existing escapes and reserved characters alone.
func escapeLoose(s string) string {
	const safe = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-._~:/?#[]@!$&'()*+,;=%"
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '%' && !(i+2 < len(s) && isHex(s[i+1:i+3])) {
			b.WriteString("%25")
			continue
		}
		if strings.IndexByte(safe, c) >= 0 {
			b.WriteByte(c)
		} else {
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}

func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] > 0x7E || s[i] < 0x21 {
			return false
		}
	}
	return true
}
