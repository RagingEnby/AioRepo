package aiorepo

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sort"
	"time"
)

const iconURL = "https://raw.githubusercontent.com/RagingEnby/RagingEnby/main/pfp.png"

type sourceKind struct {
	file        string // file name in the repo root
	name        string
	identifier  string
	description string
}

var (
	kindMain = sourceKind{
		file:        "repo.json",
		name:        "RagingEnby's AIO Source",
		identifier:  "dev.ragingenby.aiorepo",
		description: "I got really sick and tired of typing in a billion different repos. So this one repo scrapes %d AltSources and combines them into one, beautiful, united repository.",
	}
	kindSpam = sourceKind{
		file:        "repo++.json",
		name:        "RagingEnby's AIO Source++",
		identifier:  "dev.ragingenby.aiorepo.spam",
		description: "RagingEnby's AIO Source but with ONLY spam apps (99% Nabzclan slop)",
	}
)

type buildOptions struct {
	now      time.Time
	sources  int // number of sources scraped, for the description
	news     []NewsItem
	featured []string
}

func buildSource(kind sourceKind, apps []*App, opt buildOptions) *Source {
	date := opt.now.Format("[1/2/06 15:04]")
	desc := kind.description
	if kind == kindMain {
		desc = fmt.Sprintf(desc, opt.sources)
	}
	src := &Source{
		Name:         kind.name,
		Identifier:   kind.identifier,
		Description:  desc,
		Subtitle:     date + " Every single repo I could find, united.",
		IconURL:      iconURL,
		Website:      "https://ragingenby.dev/",
		PatreonURL:   "https://patreon.com/RagingEnby",
		FeaturedApps: opt.featured,
		News:         opt.news,
	}
	if kind != kindMain {
		src.Subtitle = date + " " + desc
	}
	src.Apps = append([]*App{}, apps...)
	sortApps(src.Apps)
	if src.News == nil {
		src.News = []NewsItem{}
	}
	return src
}

// sortApps orders apps newest first, with ties broken by bundle ID so the
// output does not change between runs when nothing else did.
func sortApps(apps []*App) {
	sort.SliceStable(apps, func(i, j int) bool {
		ti, tj := apps[i].lastUpdated(), apps[j].lastUpdated()
		if !ti.Equal(tj) {
			return ti.After(tj)
		}
		return apps[i].BundleIdentifier < apps[j].BundleIdentifier
	})
}

func encodeSource(src *Source) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(src); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// readSource reads a written source. A missing file is an empty source.
func readSource(path string) (*Source, error) {
	var src Source
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return &src, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(data, &src); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return &src, nil
}

// writeIfChanged writes src to path unless the only change would be the
// timestamp in the subtitle. It reports whether it wrote.
func writeIfChanged(path string, src *Source) (bool, error) {
	old, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	if err == nil {
		var prev struct {
			Subtitle string `json:"subtitle"`
		}
		if json.Unmarshal(old, &prev) == nil {
			cp := *src
			cp.Subtitle = prev.Subtitle
			same, err := encodeSource(&cp)
			if err != nil {
				return false, err
			}
			if bytes.Equal(same, old) {
				return false, nil
			}
		}
	}
	data, err := encodeSource(src)
	if err != nil {
		return false, err
	}
	return true, writeFileAtomic(path, data)
}
