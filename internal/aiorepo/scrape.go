package aiorepo

import (
	"context"
	"crypto/sha256"
	"fmt"
	"maps"
	"sync"
	"time"

	"github.com/RagingEnby/AioRepo/internal/fetch"
)

// Fetch status of one source in a run.
const (
	statusOK        = "ok"        // fetched and parsed
	statusCached    = "cached"    // unchanged since the last good fetch (304)
	statusStale     = "stale"     // failed, so the last good copy was used
	statusFailed    = "failed"    // failed with no usable copy
	statusDuplicate = "duplicate" // same content as another URL in this run
)

// maxLinks caps how many links found inside sources are queued per run.
const maxLinks = 200

type sourceResult struct {
	sourceURL
	Status   string
	Failures int
	Parsed   *ParsedSource
}

func (r *sourceResult) usable() bool {
	return r.Parsed != nil && r.Status != statusDuplicate
}

type scraper struct {
	f     *fetch.Client
	cache *diskCache
	p     *parser
	now   time.Time
}

func newScraper(f *fetch.Client, cache *diskCache, p *parser, now time.Time) *scraper {
	return &scraper{f: f, cache: cache, p: p, now: now}
}

// scrapeAll fetches every source and returns one result per URL, in input
// order.
func (s *scraper) scrapeAll(ctx context.Context, urls []sourceURL) []*sourceResult {
	results := parallel(urls, func(u sourceURL) *sourceResult { return s.scrapeOne(ctx, u) })
	// Results are in input order, so the same URL wins a duplicate every run.
	resolveDuplicates(results)
	return results
}

// linkedSources returns the source URLs mentioned inside the scraped sources
// that are not scraped themselves and not in skip (already listed or queued),
// so the maxLinks cap counts only new links. They go to the audit queue,
// never straight into the scrape.
func linkedSources(results []*sourceResult, scraped []sourceURL, skip map[string]bool) []candidate {
	known := map[string]bool{}
	maps.Copy(known, skip)
	for _, u := range scraped {
		known[normalizeURL(u.URL)] = true
	}
	var out []candidate
	for _, r := range results {
		if !r.usable() {
			continue
		}
		for _, link := range r.Parsed.Links {
			if k := normalizeURL(link); !known[k] && len(out) < maxLinks {
				known[k] = true
				out = append(out, candidate{URL: link})
			}
		}
	}
	return out
}

// parallel calls f on every item at once and returns the results in input
// order.
func parallel[T, R any](items []T, f func(T) R) []R {
	results := make([]R, len(items))
	var wg sync.WaitGroup
	for i, item := range items {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results[i] = f(item)
		}()
	}
	wg.Wait()
	return results
}

func (s *scraper) scrapeOne(ctx context.Context, u sourceURL) *sourceResult {
	r := &sourceResult{sourceURL: u}
	key := normalizeURL(u.URL)
	entry := s.cache.entry(key)
	old, oldErr := s.cache.body(key)
	var opt fetch.Options
	if oldErr == nil {
		opt.ETag, opt.LastModified = entry.ETag, entry.LastModified
	}

	resp, err := s.f.Get(ctx, u.URL, opt)

	if err == nil {
		body := resp.Body
		r.Status = statusOK
		if resp.NotModified {
			body = old
			r.Status = statusCached
		}
		if r.Parsed, err = s.p.parseSource(body); err == nil {
			if cerr := s.cache.success(key, resp.Body, resp.ETag, resp.LastModified, s.now); cerr != nil {
				fmt.Println("cache write failed for", u.URL, cerr)
			}
			fmt.Println("GOT SOURCE:", r.Parsed.Name, "APPS:", len(r.Parsed.Apps))
			return r
		}
	}

	r.Failures = s.cache.failure(key)
	r.Status = statusFailed
	if oldErr == nil && s.now.Sub(entry.LastOK) < staleLimit {
		if src, perr := s.p.parseSource(old); perr == nil {
			r.Parsed = src
			r.Status = statusStale
		}
	}
	fmt.Println("Error processing", u.URL, err, "->", r.Status)
	return r
}

// resolveDuplicates marks a result as a duplicate when an earlier result
// parsed to the same name and app versions. Comparing parsed output catches
// the same file served from two URLs or behind a redirect.
func resolveDuplicates(results []*sourceResult) {
	seen := map[string]bool{}
	for _, r := range results {
		if !r.usable() {
			continue
		}
		fp := fingerprint(r.Parsed)
		if seen[fp] {
			r.Status = statusDuplicate
			continue
		}
		seen[fp] = true
	}
}

// fingerprint identifies a parsed source by its name and every app version.
func fingerprint(p *ParsedSource) string {
	h := sha256.New()
	fmt.Fprintln(h, p.Name, len(p.Apps))
	for _, a := range p.Apps {
		fmt.Fprintln(h, a.BundleIdentifier)
		for _, v := range a.Versions {
			fmt.Fprintln(h, v.Version, v.DownloadURL)
		}
	}
	return string(h.Sum(nil))
}
