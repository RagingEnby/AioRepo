package aiorepo

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/RagingEnby/AioRepo/internal/fetch"
)

func TestNormalizeURL(t *testing.T) {
	cases := map[string]string{
		"https://Example.com/a/":      "https://example.com/a",
		"http://example.com:80/a":     "https://example.com/a",
		"https://example.com:443/a#x": "https://example.com/a",
		"https://example.com:8080/a/": "https://example.com:8080/a",
		" https://example.com ":       "https://example.com",
	}
	for in, want := range cases {
		if got := normalizeURL(in); got != want {
			t.Errorf("normalizeURL(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestRules(t *testing.T) {
	rs, err := parseRules(`
# comment
subtitle prefix Injected with
developer is Holloway
name contains IPAVault
bundle regex ^com\.happymod\.
description prefix Injected with
icon contains nabz
download contains bad.example
source is Sidelix
`)
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		app  App
		want bool
	}{
		{App{Subtitle: "injected with Satella"}, true},
		{App{Subtitle: "not injected with Satella"}, false},
		{App{DeveloperName: "holloway"}, true},
		{App{DeveloperName: "Holloway Jr"}, false},
		{App{Name: "Vitrine IPAVault"}, true},
		{App{Name: "IPAVault Pro"}, true},
		{App{BundleIdentifier: "Com.HappyMod.x"}, true},
		{App{BundleIdentifier: "com.nothappymod.x"}, false},
		{App{LocalizedDescription: "Injected with X"}, true},
		{App{IconURL: "https://nabz.vip/i.png"}, true},
		{App{DownloadURL: "https://bad.example/a"}, true},
		{App{sourceName: "sidelix"}, true},
	}
	for _, c := range cases {
		if got := rs.match(&c.app); got != c.want {
			t.Errorf("match(%+v) = %v, want %v", c.app, got, c.want)
		}
	}
	for _, bad := range []string{"developer is", "colour is red", "name near x", "name regex ("} {
		if _, err := parseRules(bad); err == nil {
			t.Errorf("parseRules(%q) accepted a bad rule", bad)
		}
	}
}

func testApp(id, dev, version, date string) *App {
	return &App{
		Name: id, BundleIdentifier: id, DeveloperName: dev,
		Versions: []*Version{{Version: version, Date: date, DownloadURL: "https://a.com/" + id + version + ".ipa"}},
	}
}

func result(tier int, name string, apps ...*App) *sourceResult {
	return &sourceResult{
		sourceURL: sourceURL{URL: "https://" + name, Tier: tier},
		Status:    statusOK,
		Parsed:    &ParsedSource{Name: name, Apps: apps},
	}
}

func TestMergeTiers(t *testing.T) {
	trusted := testApp("com.x", "Dev", "1.0", "2024-01-01T00:00:00Z")
	older := testApp("com.x", "Dev", "0.9", "2023-01-01T00:00:00Z")
	hijack := testApp("com.x", "Someone", "9.0", "2025-01-01T00:00:00Z")
	update := testApp("com.x", "dev", "1.1", "2024-06-01T00:00:00Z")
	got, _ := mergeApps([]*sourceResult{
		result(tierManual, "manual", trusted),
		result(tierFound, "appdb0", older),
		result(tierFound, "appdb1", hijack),
		result(tierFound, "appdb2", update),
	}, nil, nil)
	if len(got) != 1 {
		t.Fatalf("got %d apps", len(got))
	}
	app := got[0]
	if app.DeveloperName != "dev" || app.Version != "1.1" {
		t.Errorf("pick = %s %s, want the same-developer update", app.DeveloperName, app.Version)
	}
	var versions []string
	for _, v := range app.Versions {
		versions = append(versions, v.Version)
	}
	if !reflect.DeepEqual(versions, []string{"1.1", "1.0", "0.9"}) {
		t.Errorf("versions = %v, want [1.1 1.0 0.9] without the other developer's 9.0", versions)
	}
	if app.sourceName != "appdb2" {
		t.Errorf("sourceName = %q", app.sourceName)
	}
}

func TestMergeSameTier(t *testing.T) {
	pal := testApp("com.pal", "D", "1", "2024-01-01T00:00:00Z")
	pal.isPAL = true
	got, _ := mergeApps([]*sourceResult{
		result(tierFound, "a", testApp("com.x", "A", "1", "2024-01-01T00:00:00Z")),
		result(tierFound, "b", testApp("com.x", "B", "2", "2025-01-01T00:00:00Z"), pal, &App{BundleIdentifier: "com.none"}),
	}, nil, nil)
	if len(got) != 1 || got[0].Version != "2" {
		t.Errorf("got %v, want only the newer com.x", got)
	}
}

func TestMergeBlockAndCap(t *testing.T) {
	a := testApp("com.a", "Dev", "1", "2024-01-01T00:00:00Z")
	for i := 2; i <= 15; i++ {
		a.Versions = append(a.Versions, &Version{Version: strings.Repeat("v", i), Date: "2023-01-01T00:00:00Z", DownloadURL: "https://a.com/x"})
	}
	b := testApp("com.b", "Bad", "1", "2024-01-01T00:00:00Z")
	block, _ := parseRules("developer is bad")
	got, _ := mergeApps([]*sourceResult{result(0, "s", a, b)}, block, nil)
	if len(got) != 1 || got[0].BundleIdentifier != "com.a" {
		t.Fatalf("blocked app kept: %v", got)
	}
	if n := len(got[0].Versions); n != maxVersions {
		t.Errorf("versions = %d, want %d", n, maxVersions)
	}
}

func TestMergeNoTakeoverAfterUpdate(t *testing.T) {
	got, _ := mergeApps([]*sourceResult{
		result(tierManual, "manual", testApp("com.x", "Dev", "1.0", "2024-01-01T00:00:00Z")),
		result(tierFound, "a", testApp("com.x", "Dev", "1.1", "2024-06-01T00:00:00Z")),
		result(tierFound, "b", testApp("com.x", "Someone", "9.0", "2025-01-01T00:00:00Z")),
	}, nil, nil)
	if len(got) != 1 || got[0].DeveloperName != "Dev" || got[0].Version != "1.1" || len(got[0].Versions) != 2 {
		t.Errorf("got %+v, want Dev 1.1 with 2 versions", got[0])
	}
}

func TestMergeKeepsPickedDownload(t *testing.T) {
	official := testApp("com.x", "Dev", "2", "2024-03-01T00:00:00Z")
	own := &Version{Version: "1", Date: "2024-01-01T00:00:00Z", DownloadURL: "https://official/1.ipa"}
	official.Versions = append(official.Versions, own)
	mirror := testApp("com.x", "Dev", "1", "2024-02-01T00:00:00Z")
	got, _ := mergeApps([]*sourceResult{result(tierManual, "m", official), result(tierFound, "f", mirror)}, nil, nil)
	if len(got) != 1 || len(got[0].Versions) != 2 || got[0].Versions[1] != own {
		t.Errorf("the mirror replaced the official download: %+v", got[0].Versions)
	}
}

func TestMergeRepeatedListing(t *testing.T) {
	v := func(name, version string) *App {
		a := testApp("com.x", "Unknown", version, "2024-0"+version+"-01T00:00:00Z")
		a.Name = name
		return a
	}
	got, _ := mergeApps([]*sourceResult{
		result(tierFound, "a", v("X", "1"), v("X", "3"), v("X Mod", "2")),
		result(tierFound, "b", v("X", "2")),
	}, nil, nil)
	var versions []string
	for _, v := range got[0].Versions {
		versions = append(versions, v.Version)
	}
	if !reflect.DeepEqual(versions, []string{"3", "1"}) {
		t.Errorf("versions = %v, want only source a's own X entries", versions)
	}
}

func TestCombineURLs(t *testing.T) {
	got := combineURLs(
		[]string{"https://b.com/", "https://byhand.com", "https://dead.com"},
		[]string{"https://b.com", "https://a.com", "https://bad.com", "https://byhand.com", "https://dead.com"},
		[]string{"https://dead.com"}, []string{"https://bad.com", "https://byhand.com"})
	want := []sourceURL{{"https://b.com/", tierManual}, {"https://byhand.com", tierManual}, {"https://a.com", tierFound}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestAppdbFallsBackToLastList(t *testing.T) {
	body := `{"data": [{"url": "https://a.com"}]}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(body)) }))
	defer srv.Close()
	cache, err := loadCache(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, body = range []string{body, `{"data": []}`, "not json"} {
		got, err := appdbRepos(context.Background(), fetch.New(), cache, srv.URL, testNow)
		if !reflect.DeepEqual(got, []string{"https://a.com"}) || (err == nil) != strings.Contains(body, "a.com") {
			t.Errorf("reply %s: got %v, %v", body, got, err)
		}
	}
}

func TestMergeKeepsCleanAppBesideSpamCopy(t *testing.T) {
	spam, err := parseRules("subtitle prefix Injected with")
	if err != nil {
		t.Fatal(err)
	}
	for _, spamFirst := range []bool{false, true} {
		clean := testApp("com.x", "Dev", "1", "2024-01-01T00:00:00Z")
		modded := testApp("com.x", "Dev", "2", "2025-01-01T00:00:00Z")
		modded.Subtitle = "Injected with tweaks"
		apps := []*App{clean, modded}
		if spamFirst {
			apps = []*App{modded, clean}
		}
		gotMain, gotSpam := mergeApps([]*sourceResult{result(tierFound, "a", apps[0]), result(tierFound, "b", apps[1])}, nil, spam)
		if len(gotMain) != 1 || gotMain[0] != clean || len(clean.Versions) != 1 {
			t.Errorf("spamFirst=%v: main = %v, want only the clean app with its own version", spamFirst, gotMain)
		}
		if len(gotSpam) != 1 || gotSpam[0] != modded || len(modded.Versions) != 1 {
			t.Errorf("spamFirst=%v: spam = %v, want only the modded app with its own version", spamFirst, gotSpam)
		}
	}
}

func TestSortAppsTieBreak(t *testing.T) {
	apps := []*App{
		testApp("com.b", "", "1", "2024-01-01T00:00:00Z"),
		testApp("com.a", "", "1", "2024-01-01T00:00:00Z"),
		testApp("com.c", "", "1", "2025-01-01T00:00:00Z"),
	}
	sortApps(apps)
	var ids []string
	for _, a := range apps {
		ids = append(ids, a.BundleIdentifier)
	}
	if !reflect.DeepEqual(ids, []string{"com.c", "com.a", "com.b"}) {
		t.Errorf("order = %v", ids)
	}
}

func TestScarlet(t *testing.T) {
	seen := &seenState{Versions: map[string]string{"com.y@2": "2025-01-01T00:00:00Z"}}
	p := newParser(testNow, seen.versionDate(testNow))
	src, err := p.parseSource([]byte(`{
		"META": {"repoName": "Scarlet Test"},
		"Tweaked": [
			{"name": "Y", "version": "2", "down": "https://a.com/y.ipa", "bundleID": "com.y", "dev": "D", "icon": "https://a.com/y.png", "changelog": "fixes"},
			{"name": "Bad", "version": "1", "down": "", "bundleID": "com.bad"}
		],
		"Games": [{"name": "Z", "version": "1", "down": "https://a.com/z.ipa", "bundleID": "com.z", "screenshots": ["https://a.com/s.png"]}]
	}`))
	if err != nil {
		t.Fatal(err)
	}
	if src.Name != "Scarlet Test" || len(src.Apps) != 2 {
		t.Fatalf("source = %s with %d apps", src.Name, len(src.Apps))
	}
	z, y := src.Apps[0], src.Apps[1] // keys are read in sorted order
	if y.VersionDate != "2024-12-31T19:00:00-05:00" || y.VersionDescription != "fixes" || y.DeveloperName != "D" || !y.undated {
		t.Errorf("y = %+v", y)
	}
	if !z.lastUpdated().Equal(testNow) || seen.Versions["com.z@1"] == "" {
		t.Errorf("new scarlet version not dated now and recorded: %s %v", z.VersionDate, seen.Versions)
	}
	if z.Screenshots == nil || len(z.Screenshots.IPhone) != 1 {
		t.Errorf("screenshots = %+v", z.Screenshots)
	}
	if z.DeveloperName != "Unknown" || z.LocalizedDescription != "Z" || z.IconURL != iconURL {
		t.Errorf("defaults not applied: %+v", z)
	}
}

func TestHybridSourceUsesAltStoreHalf(t *testing.T) {
	src, err := testParser.parseSource([]byte(`{
		"name": "Hybrid", "META": {"repoName": "Hybrid"},
		"apps": [{"name": "E", "bundleIdentifier": "com.e", "bundleID": "com.e", "versions": [],
			"version": "2", "versionDate": "2026-05-18", "downloadURL": "https://a.com/e.ipa", "down": "https://a.com/e.ipa"}]
	}`))
	if err != nil {
		t.Fatal(err)
	}
	a := src.Apps[0]
	if a.undated || a.VersionDate != "2026-05-18T00:00:00-04:00" {
		t.Errorf("hybrid app = undated %v, date %s; want the AltStore date", a.undated, a.VersionDate)
	}
}

func TestDatedCopyBeatsScarletCopy(t *testing.T) {
	scarlet := testApp("com.x", "D", "2", "2026-06-01T00:00:00Z")
	scarlet.undated = true
	dated := testApp("com.x", "D", "1", "2026-01-01T00:00:00Z")
	if !replaces(dated, scarlet, true) || replaces(scarlet, dated, true) {
		t.Error("the dated copy must win in either order")
	}
}

func TestSourceLinks(t *testing.T) {
	src, err := testParser.parseSource([]byte(`{
		"name": "S", "sourceURL": "https://s.com/self.json",
		"apps": [{"name": "A", "bundleIdentifier": "com.a",
			"localizedDescription": "Add altstore://source?url=https%3A%2F%2Fo.com%2Fother.json or sidestore://source?url=https://t.com/x.json) or altstore://source?url=nope"}]
	}`))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"https://s.com/self.json", "https://o.com/other.json", "https://t.com/x.json"}
	if !reflect.DeepEqual(src.Links, want) {
		t.Errorf("links = %v, want %v", src.Links, want)
	}
}

func TestInferCategory(t *testing.T) {
	cases := []struct{ name, desc, want string }{
		{"Delta", "Nintendo emulator for iOS", "games"},
		{"uYouPlus", "YouTube with no ads", "photo-video"},
		{"Discord++", "A tweaked chat client", "social"},
		{"iTerm", "A terminal for remote servers", "developer"},
		{"Discord", "video or photo", "social"}, // a name match counts three times
		{"Thing", "manga game", "games"},        // categoryOrder breaks the tie
		{"Blank", "Nothing here", ""},
	}
	for _, c := range cases {
		if got := inferCategory(c.name, c.desc); got != c.want {
			t.Errorf("inferCategory(%q, %q) = %q, want %q", c.name, c.desc, got, c.want)
		}
	}
	a := &App{Name: "Thing", Category: "Tweaked Apps"}
	fixCategory(a)
	if a.Category != "other" {
		t.Errorf("unknown category became %q, want other", a.Category)
	}
	a = &App{Name: "YouTube", Category: "utilities"}
	fixCategory(a)
	if a.Category != "utilities" {
		t.Errorf("valid category became %q, want utilities", a.Category)
	}
}

func TestNews(t *testing.T) {
	now := time.Date(2026, 6, 10, 12, 0, 0, 0, localTZ)
	seen := &seenState{Apps: map[string]string{"com.old": "", "com.day7": "2026-06-04", "com.day8": "2026-06-03"}}
	apps := []*App{{Name: "Old", BundleIdentifier: "com.old"}, {Name: "Day7", BundleIdentifier: "com.day7"}, {Name: "Day8", BundleIdentifier: "com.day8"}, {Name: "New", BundleIdentifier: "com.new"}}
	seen.markApps(apps, now)
	news := buildNews(apps, seen, now)
	if len(news) != 2 || news[1].Caption != "Day7" {
		t.Fatalf("news = %+v", news)
	}
	item := news[0]
	if item.Identifier != "new-apps-2026-06-10" || item.Title != "1 new app" || item.Caption != "New" || item.TintColor == "" {
		t.Errorf("item = %+v", item)
	}

	var many []*App
	for i := 9; i > 0; i-- {
		name := fmt.Sprintf("App %d", i)
		many = append(many, &App{Name: name, BundleIdentifier: name})
	}
	seen.markApps(many, now)
	item = buildNews(many, seen, now)[0]
	if item.Title != "9 new apps" || item.Caption != "App 1, App 2, App 3, App 4, App 5, App 6, App 7, App 8, and 1 more" {
		t.Errorf("busy day item = %+v", item)
	}
}

func TestWriteIfChanged(t *testing.T) {
	path := filepath.Join(t.TempDir(), "repo.json")
	apps := []*App{testApp("com.a", "D", "1", "2024-01-01T00:00:00Z")}
	t1 := time.Date(2026, 1, 1, 1, 0, 0, 0, localTZ)
	if wrote, err := writeIfChanged(path, buildSource(kindMain, apps, buildOptions{now: t1})); err != nil || !wrote {
		t.Fatalf("first write: %v %v", wrote, err)
	}
	t2 := t1.Add(6 * time.Hour)
	if wrote, err := writeIfChanged(path, buildSource(kindMain, apps, buildOptions{now: t2})); err != nil || wrote {
		t.Errorf("timestamp-only change was written: %v %v", wrote, err)
	}
	apps = append(apps, testApp("com.b", "D", "1", "2024-01-01T00:00:00Z"))
	if wrote, err := writeIfChanged(path, buildSource(kindMain, apps, buildOptions{now: t2})); err != nil || !wrote {
		t.Errorf("real change not written: %v %v", wrote, err)
	}
	if src, err := readSource(path); err != nil || len(src.Apps) != 2 {
		t.Errorf("readSource = %+v, %v", src, err)
	}
}

func TestScraperCacheAndStaleFallback(t *testing.T) {
	const body = `{"name": "S", "apps": [{"name": "A", "bundleIdentifier": "com.a", "versions": [{"version": "1", "date": "2024-01-01", "downloadURL": "https://a.com/a.ipa"}]}]}`
	var mode atomic.Value
	mode.Store("ok")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch mode.Load() {
		case "ok":
			if r.Header.Get("If-None-Match") == `"v1"` {
				w.WriteHeader(http.StatusNotModified)
				return
			}
			w.Header().Set("ETag", `"v1"`)
			w.Write([]byte(body))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	dir := t.TempDir()
	cache, err := loadCache(dir)
	if err != nil {
		t.Fatal(err)
	}
	f := fetch.New()
	s := newScraper(f, cache, testParser, testNow)
	u := sourceURL{URL: srv.URL + "/s.json"}

	run := func() *sourceResult { return s.scrapeAll(context.Background(), []sourceURL{u})[0] }
	if r := run(); r.Status != statusOK || len(r.Parsed.Apps) != 1 {
		t.Fatalf("first fetch: %+v", r)
	}
	// The first fetch is past the stale limit when the source goes down, so the
	// fallback works only if each 304 counts as a success.
	for _, day := range []int{2, 4} {
		s.now = testNow.AddDate(0, 0, day)
		mode.Store("ok")
		if r := run(); r.Status != statusCached || r.Parsed == nil {
			t.Fatalf("conditional fetch: %+v", r)
		}
		s.now = s.now.AddDate(0, 0, 2)
		mode.Store("down")
		if r := run(); r.Status != statusStale || r.Parsed == nil || r.Failures != 1 {
			t.Fatalf("stale fallback: %+v", r)
		}
	}
	if err := cache.save(); err != nil {
		t.Fatal(err)
	}
	key := normalizeURL(u.URL)
	if c, err := loadCache(dir); err != nil || c.entry(key) != cache.entry(key) {
		t.Fatalf("reloaded cache differs: %v", err)
	}

	// Past the stale limit the cached copy is no longer used.
	s.now = s.now.Add(staleLimit + time.Hour)
	if r := run(); r.Status != statusFailed || r.Parsed != nil {
		t.Errorf("expired cache still used: %+v", r)
	}
}

func TestDuplicates(t *testing.T) {
	a := testApp("com.a", "D", "1", "2024-01-01T00:00:00Z")
	r1 := result(0, "same", a)
	r2 := result(0, "same", a)
	r2.URL = "https://other"
	r3 := result(0, "same", testApp("com.a", "D", "2", "2024-01-01T00:00:00Z"))
	resolveDuplicates([]*sourceResult{r1, r2, r3})
	if r1.Status != statusOK || r2.Status != statusDuplicate || r3.Status != statusOK {
		t.Errorf("statuses = %s %s %s", r1.Status, r2.Status, r3.Status)
	}
}

func TestCandidateQueue(t *testing.T) {
	path := filepath.Join(t.TempDir(), "candidates.json")
	recent := testNow.Add(-24 * time.Hour).Format(time.RFC3339)
	stale := testNow.AddDate(-2, 0, 0).Format(time.RFC3339)
	add := []candidate{
		{URL: "https://raw.githubusercontent.com/a/popular/HEAD/s.json", Repo: "a/popular", Stars: 500, PushedAt: recent},
		{URL: "https://raw.githubusercontent.com/b/fork/HEAD/s.json", Repo: "b/fork", Stars: 5, Fork: true, PushedAt: recent},
		{URL: "https://raw.githubusercontent.com/c/old/HEAD/s.json", Repo: "c/old", Stars: 600, PushedAt: stale},
		{URL: "https://raw.githubusercontent.com/d/shelved/HEAD/s.json", Repo: "d/shelved", Stars: 500, Archived: true, PushedAt: recent},
		{URL: "https://raw.githubusercontent.com/e/small/HEAD/s.json", Repo: "e/small", Stars: 5, PushedAt: recent},
		{URL: "https://example.com/source.json"},
		{URL: "https://done.example/source.json"},
	}
	known := map[string]bool{normalizeURL("https://done.example/source.json"): true}
	n, err := mergeCandidates(path, add, known, testNow)
	if err != nil || n != 6 {
		t.Fatalf("added %d, %v", n, err)
	}
	cs, _ := loadCandidates(path)
	var order []string
	for _, c := range cs {
		order = append(order, c.Repo)
	}
	if !reflect.DeepEqual(order, []string{"a/popular", "c/old", "d/shelved", "e/small", "b/fork", ""}) {
		t.Errorf("order = %v", order)
	}

	// Once audited, a source leaves the queue on the next merge. One found
	// again gets its new star count.
	known[normalizeURL(add[0].URL)] = true
	starred := add[1]
	starred.Stars = 1 << 20
	if _, err := mergeCandidates(path, []candidate{starred}, known, testNow.AddDate(0, 0, 1)); err != nil {
		t.Fatal(err)
	}
	if cs, _ := loadCandidates(path); len(cs) != 5 || cs[0].Repo != "b/fork" {
		t.Errorf("queue after second merge: %+v", cs)
	}
}

func TestLinkedSourcesSkipScraped(t *testing.T) {
	r := result(0, "s")
	r.Parsed.Links = []string{"https://s/", "https://other.com/x.json", "https://other.com/x.json/"}
	got := linkedSources([]*sourceResult{r}, []sourceURL{{URL: "https://s"}}, nil)
	if len(got) != 1 || got[0].URL != "https://other.com/x.json" {
		t.Errorf("links = %+v", got)
	}
}

func TestLinkedSourcesCapCountsOnlyNewLinks(t *testing.T) {
	r := result(0, "s")
	skip := map[string]bool{}
	for i := 0; i < maxLinks; i++ {
		u := fmt.Sprintf("https://old.com/%03d.json", i)
		r.Parsed.Links = append(r.Parsed.Links, u)
		skip[normalizeURL(u)] = true
	}
	for i := 0; i <= maxLinks; i++ {
		r.Parsed.Links = append(r.Parsed.Links, fmt.Sprintf("https://zz.com/%03d.json", i))
	}
	got := linkedSources([]*sourceResult{r}, nil, skip)
	if len(got) != maxLinks || got[0].URL != "https://zz.com/000.json" {
		t.Errorf("got %d links: %+v", len(got), got)
	}
}

func TestAppendURLFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "d.txt")
	if err := os.WriteFile(path, []byte("https://a.com/x.json\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := appendURLFile(path, "c", []string{"https://b.com/y.json", "https://c.com/z.json"}); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(path)
	if want := "https://a.com/x.json\n\n# c\nhttps://b.com/y.json\nhttps://c.com/z.json\n"; string(got) != want {
		t.Errorf("file = %q, want %q", got, want)
	}
}
