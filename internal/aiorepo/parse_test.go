package aiorepo

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestParseDate(t *testing.T) {
	cases := map[string]string{
		"2023-02-17":                      "2023-02-17T00:00:00-05:00",
		"2023-2-7":                        "2023-02-07T00:00:00-05:00",
		"2023-02-17T12:00:00-06:00":       "2023-02-17T13:00:00-05:00",
		"2023-02-17T12:00:00Z":            "2023-02-17T07:00:00-05:00",
		"2023-02-17T12:00:00.123Z":        "2023-02-17T07:00:00-05:00",
		"2023-02-17T12:00:00+0000":        "2023-02-17T07:00:00-05:00",
		"2023-07-17 12:00:00":             "2023-07-17T12:00:00-04:00",
		"17-02-2023":                      "2023-02-17T00:00:00-05:00",
		"2023-17-02":                      "2023-02-17T00:00:00-05:00",
		"2023-02-17T12:00Z":               "2023-02-17T07:00:00-05:00",
		"2023-02-17 12:00:00Z":            "2023-02-17T07:00:00-05:00",
		"2023-02-17 12:00:00 -0500":       "2023-02-17T12:00:00-05:00",
		"2023-02-17 12:00:00 +0000 UTC":   "2023-02-17T07:00:00-05:00",
		"Fri, 17 Feb 2023 12:00:00 -0500": "2023-02-17T12:00:00-05:00",
		"Fri, 17 Feb 2023 12:00:00 GMT":   "2023-02-17T07:00:00-05:00",
		"2023-02-17T12:00:00":             "2023-02-17T12:00:00-05:00",
		"2023-02-17T12:00":                "2023-02-17T12:00:00-05:00",
		"2023-02-17 12:00":                "2023-02-17T12:00:00-05:00",
		"02-17-2023":                      "2023-02-17T00:00:00-05:00",
		"03-02-2023":                      "2023-02-03T00:00:00-05:00",
		"17-02-2023 10:00":                "2023-02-17T00:00:00-05:00",
		"1676635200000":                   "2023-02-17T07:00:00-05:00",
	}
	for in, want := range cases {
		got, err := parseDate(in)
		if err != nil {
			t.Errorf("parseDate(%q): %v", in, err)
			continue
		}
		if s := got.Format(time.RFC3339); s != want {
			t.Errorf("parseDate(%q) = %s, want %s", in, s, want)
		}
	}
	if got, err := parseDate(json.Number("1676635200")); err != nil || !got.Equal(time.Unix(1676635200, 0)) {
		t.Errorf("unix seconds: %v %v", got, err)
	}
	for _, bad := range []string{"not a date", "2023", "20230217", "NaN", "Inf", "1e9", "9999999999999999999999"} {
		if got, err := parseDate(bad); err == nil {
			t.Errorf("parseDate(%q) = %v, want error", bad, got)
		}
	}
}

var testNow = time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)

var testParser = newParser(testNow, nil)

func TestFutureDateClamped(t *testing.T) {
	app := testParser.parseApp(decode(t, `{
		"name": "F", "bundleIdentifier": "com.f",
		"versions": [{"version": "1", "date": "2099-01-01", "downloadURL": "https://a.com/f.ipa"}]
	}`))
	if app == nil || !app.lastUpdated().Equal(testNow) {
		t.Fatalf("future date not clamped: %+v", app)
	}
}

func TestCleanURL(t *testing.T) {
	cases := map[string]string{
		"https://a.com/x.ipa":         "https://a.com/x.ipa",
		" https://a.com/my app.ipa ":  "https://a.com/my%20app.ipa",
		"https://a.com/x?n=a b&c=é":   "https://a.com/x?n=a%20b&c=%C3%A9",
		"https://a.com/%40user/x.ipa": "https://a.com/%40user/x.ipa",
		"https://a.com/x?n=100%":      "https://a.com/x?n=100%25",
	}
	for in, want := range cases {
		got, ok := cleanURL(in)
		if !ok || got != want {
			t.Errorf("cleanURL(%q) = %q, %v; want %q", in, got, ok, want)
		}
	}
	for _, bad := range []string{"", "ftp://a.com/x", "/relative/path", "itms-services://?x", "https://", "https://exämple.com/x"} {
		if got, ok := cleanURL(bad); ok {
			t.Errorf("cleanURL(%q) = %q, want rejection", bad, got)
		}
	}
}

func TestTintColor(t *testing.T) {
	cases := map[string]string{
		"#abc": "#ABC", "ff00aa": "#FF00AA", "#80FF00AA": "#FF00AA",
		"": "", "red": "", "#12345": "", "#GGGGGG": "",
	}
	for in, want := range cases {
		if got := tintColor(in); got != want {
			t.Errorf("tintColor(%q) = %q, want %q", in, got, want)
		}
	}
}

func decode(t *testing.T, s string) object {
	t.Helper()
	var o object
	dec := json.NewDecoder(strings.NewReader(s))
	dec.UseNumber()
	if err := dec.Decode(&o); err != nil {
		t.Fatal(err)
	}
	return o
}

func TestParseAppLegacyLayout(t *testing.T) {
	app := testParser.parseApp(decode(t, `{
		"name": "Old", "bundleIdentifier": "com.old", "iconURL": "", "versions": null,
		"version": 1.5, "versionDate": "2020-1-2", "downloadURL": "https://a.com/old.ipa",
		"size": "1234", "versionDescription": "notes",
		"screenshotURLs": ["https://a.com/1.png", 5]
	}`))
	if app == nil {
		t.Fatal("app dropped")
	}
	if len(app.Versions) != 1 || app.Versions[0].Version != "1.5" || app.Versions[0].Size != 1234 {
		t.Fatalf("versions = %+v", app.Versions[0])
	}
	if app.DeveloperName != "Unknown" || app.LocalizedDescription != "Old" || app.IconURL != iconURL {
		t.Errorf("defaults not applied: %+v", app)
	}
	if app.VersionDescription != "notes" || app.DownloadURL != "https://a.com/old.ipa" {
		t.Errorf("legacy mirror fields: %+v", app)
	}
	if app.Screenshots == nil || len(app.Screenshots.IPhone) != 1 {
		t.Errorf("screenshots = %+v", app.Screenshots)
	}
}

func TestParseAppVersions(t *testing.T) {
	app := testParser.parseApp(decode(t, `{
		"name": "A", "bundleIdentifier": "com.a", "developerName": "Dev",
		"localizedDescription": "d", "iconURL": "https://a.com/i.png", "tintColor": "nope",
		"versions": [
			{"version": "1.0", "date": "2024-01-01", "downloadURL": "https://a.com/1.ipa", "size": -1, "sha256": "abc"},
			{"version": "2.0", "date": "2024-03-01", "downloadURL": "https://a.com/2.ipa", "size": 20.0},
			{"version": "2.0", "date": "2024-02-01", "downloadURL": "https://a.com/2old.ipa", "size": 20},
			{"version": "3.0", "date": "2024-04-01", "downloadURL": "", "size": 30},
			{"version": "4.0", "date": "garbage", "downloadURL": "https://a.com/4.ipa", "size": 40}
		],
		"appPermissions": {"entitlements": [{"name": "com.apple.x"}, "com.apple.y", "com.apple.x"],
			"privacy": [{"name": "Camera", "usageDescription": "cam"}, {"name": "NSMicrophoneUsageDescription", "usageDescription": "mic"}]},
		"screenshots": {"ipad": [
			{"imageURL": "https://a.com/1.png", "width": 32767, "height": 10},
			{"imageURL": "https://a.com/2.png", "width": 32768, "height": 10},
			{"imageURL": "https://a.com/3.png", "width": 0, "height": 10}
		]}
	}`))
	if app == nil {
		t.Fatal("app dropped")
	}
	var got []string
	for _, v := range app.Versions {
		got = append(got, fmt.Sprint(v.Version, " ", v.DownloadURL, " ", v.Size))
	}
	want := []string{"2.0 https://a.com/2.ipa 20", "1.0 https://a.com/1.ipa 0"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("versions = %v, want %v", got, want)
	}
	if v := app.Versions[1]; v.Size != 0 || v.SHA256 != "" {
		t.Errorf("bad size or sha256 kept: %+v", v)
	}
	if app.TintColor != "" {
		t.Errorf("bad tint color kept: %q", app.TintColor)
	}
	if !reflect.DeepEqual(app.AppPermissions.Entitlements, []string{"com.apple.x", "com.apple.y"}) {
		t.Errorf("entitlements = %v", app.AppPermissions.Entitlements)
	}
	if !reflect.DeepEqual(app.AppPermissions.Privacy, map[string]string{"NSCameraUsageDescription": "cam", "NSMicrophoneUsageDescription": "mic"}) {
		t.Errorf("privacy = %v", app.AppPermissions.Privacy)
	}
	shots := []Screenshot{
		{ImageURL: "https://a.com/1.png", Width: 32767, Height: 10},
	}
	if !reflect.DeepEqual(app.Screenshots.IPad, shots) {
		t.Errorf("screenshots = %+v, want %+v", app.Screenshots.IPad, shots)
	}
}

func TestParseAppObjectPermissionsAndPatreon(t *testing.T) {
	app := testParser.parseApp(decode(t, `{
		"name": "A", "bundleIdentifier": "com.a",
		"appPermissions": {"entitlements": {"com.apple.y": true, "com.apple.x": true}, "privacy": {"NSCameraUsageDescription": "cam"}},
		"patreon": {"pledge": "Custom", "currency": "USD", "tiers": ["1", 2], "hidden": true}
	}`))
	perms := &AppPermissions{
		Entitlements: []string{"com.apple.x", "com.apple.y"},
		Privacy:      map[string]string{"NSCameraUsageDescription": "cam"},
	}
	if !reflect.DeepEqual(app.AppPermissions, perms) {
		t.Errorf("permissions = %+v, want %+v", app.AppPermissions, perms)
	}
	patreon := &Patreon{Pledge: "custom", Currency: "USD", Tiers: []string{"1", "2"}, Hidden: true}
	if !reflect.DeepEqual(app.Patreon, patreon) {
		t.Errorf("patreon = %+v, want %+v", app.Patreon, patreon)
	}
}

func TestParseLegacyReleaseNotes(t *testing.T) {
	app := testParser.parseApp(decode(t, `{
		"name": "A", "bundleIdentifier": "com.a", "version": "1", "versionDate": "2024-01-01",
		"downloadURL": "https://a.com/a.ipa", "localizedDescription": "About the app", "versionDescription": "Fixed a crash"
	}`))
	if app.VersionDescription != "Fixed a crash" || app.LocalizedDescription != "About the app" {
		t.Errorf("notes = %q, description = %q", app.VersionDescription, app.LocalizedDescription)
	}
}

func TestPledgeIsValidJSON(t *testing.T) {
	for in, want := range map[string]any{"NaN": nil, "inf": nil, "-Inf": nil, "5": 5.0} {
		if p := parsePatreon(object{"pledge": in}); p.Pledge != want {
			t.Errorf("pledge %q = %v, want %v", in, p.Pledge, want)
		}
	}
}

func TestParseAppRejects(t *testing.T) {
	for _, s := range []string{
		`{"bundleIdentifier": "com.a"}`,
		`{"name": "A"}`,
	} {
		if app := testParser.parseApp(decode(t, s)); app != nil {
			t.Errorf("parseApp(%s) kept the app", s)
		}
	}
}

func TestParseSourceErrors(t *testing.T) {
	if _, err := testParser.parseSource([]byte(`{"apps": [{}]}`)); err != errNoName {
		t.Errorf("no name: %v", err)
	}
	if _, err := testParser.parseSource([]byte(`{"name": "x", "apps": []}`)); err != errNoApps {
		t.Errorf("no apps: %v", err)
	}
	if _, err := testParser.parseSource([]byte("\xEF\xBB\xBF" + `{"name": "x", "apps": [{"name": "a"}]}`)); err != nil {
		t.Errorf("bom: %v", err)
	}
}
