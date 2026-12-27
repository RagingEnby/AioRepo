package aiorepo

import (
	"context"
	"fmt"
	"maps"
	"os"
	"time"

	"github.com/RagingEnby/AioRepo/internal/fetch"
)

// minKeepRatio stops a run that would shrink repo.json below this share of
// its last size, which usually means a scraping bug or a large outage. Set
// AIOREPO_FORCE=1 to write anyway.
const minKeepRatio = 0.7

func runUpdate(ctx context.Context) error {
	now := time.Now().In(localTZ).Truncate(time.Second)

	spamRules, err := loadRules(spamFile)
	if err != nil {
		return err
	}
	blockRules, err := loadRules(blockFile)
	if err != nil {
		return err
	}
	seen, err := loadSeen(seenFile)
	if err != nil {
		return err
	}
	cache, err := loadCache(cacheDir)
	if err != nil {
		return err
	}

	f := fetch.New()
	urls, err := repoURLs(ctx, f)
	if err != nil {
		return err
	}
	fmt.Println("REPO URLS:", len(urls))

	s := newScraper(f, cache, newParser(now, seen.versionDate(now)), now)
	results := s.scrapeAll(ctx, urls)
	if err := cache.save(); err != nil {
		return fmt.Errorf("save cache: %w", err)
	}

	usable := 0
	var dead []string
	for _, r := range results {
		if r.usable() {
			usable++
		}
		if r.Status == statusFailed && r.Failures >= deadAfter {
			dead = append(dead, r.URL)
		}
	}
	fmt.Println("SOURCES OK:", usable)
	if usable == 0 {
		return fmt.Errorf("no sources could be fetched, refusing to overwrite output")
	}

	var mainApps, spam []*App
	for _, app := range mergeApps(results, blockRules) {
		fixCategory(app)
		app.attribute()
		if spamRules.match(app) {
			spam = append(spam, app)
		} else {
			mainApps = append(mainApps, app)
		}
	}

	if os.Getenv("AIOREPO_FORCE") != "1" {
		prev, err := readSource(kindMain.file)
		if err != nil {
			return err
		}
		if float64(len(mainApps)) < minKeepRatio*float64(len(prev.Apps)) {
			return fmt.Errorf("repo.json would drop from %d to %d apps; set AIOREPO_FORCE=1 to write it anyway", len(prev.Apps), len(mainApps))
		}
	}

	seen.markApps(mainApps, now)
	feat, err := featured(mainApps)
	if err != nil {
		return err
	}
	opt := buildOptions{now: now, sources: usable, news: buildNews(mainApps, seen, now), featured: feat}

	for _, w := range []struct {
		kind sourceKind
		apps []*App
		opt  buildOptions
	}{
		{kindMain, mainApps, opt},
		{kindSpam, spam, buildOptions{now: now}},
	} {
		wrote, err := writeIfChanged(w.kind.file, buildSource(w.kind, w.apps, w.opt))
		if err != nil {
			return err
		}
		if wrote {
			fmt.Printf("WROTE %s (%d apps)\n", w.kind.file, len(w.apps))
		} else {
			fmt.Printf("UNCHANGED %s (%d apps)\n", w.kind.file, len(w.apps))
		}
	}

	if err := seen.save(seenFile); err != nil {
		return err
	}
	if err := appendURLFile(deadFile, fmt.Sprintf("failed %d runs in a row as of %s", deadAfter, now.Format(time.DateOnly)), dead); err != nil {
		return err
	}
	queued, err := queueLinked(results, urls, now)
	if err != nil {
		return err
	}
	fmt.Printf("QUEUED %d linked sources for audit, DEAD %d\n", queued, len(dead))
	return nil
}

// queueLinked adds links to other sources to the audit queue and returns how
// many are new. They are not scraped until the audit moves them to urls.txt.
func queueLinked(results []*sourceResult, urls []sourceURL, now time.Time) (int, error) {
	known, err := knownSources()
	if err != nil {
		return 0, err
	}
	queue, err := loadCandidates(candidatesFile)
	if err != nil {
		return 0, err
	}
	skip := maps.Clone(known)
	for _, c := range queue {
		skip[normalizeURL(c.URL)] = true
	}
	return mergeCandidates(candidatesFile, linkedSources(results, urls, skip), known, now)
}
