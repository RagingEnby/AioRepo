package aiorepo

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/RagingEnby/AioRepo/internal/fetch"
)

// Source tiers. A lower tier wins a bundle ID collision. See mergeApps.
const (
	tierManual = iota // urls.txt, picked by hand
	tierFound         // appdb
)

const (
	manualFile = "urls.txt"
	deadFile   = "dead.txt"
)

type sourceURL struct {
	URL  string
	Tier int
}

// repoURLs gathers the source URLs to scrape from urls.txt and appdb.
func repoURLs(ctx context.Context, f *fetch.Client, cache *diskCache, now time.Time) ([]sourceURL, error) {
	dead, err := readURLFileOptional(deadFile)
	if err != nil {
		return nil, err
	}
	rejected, err := readURLFileOptional(rejectedFile)
	if err != nil {
		return nil, err
	}
	manual, err := readURLFile(manualFile)
	if err != nil {
		return nil, err
	}
	found, err := appdbRepos(ctx, f, cache, appdbURL, now)
	if err != nil {
		fmt.Fprintf(os.Stderr, "warning: appdb: %v (%d cached urls used)\n", err, len(found))
	}
	fmt.Printf("%s: %d urls\nappdb: %d urls\n", manualFile, len(manual), len(found))
	return combineURLs(manual, found, dead, rejected), nil
}

// combineURLs drops dead URLs and duplicates. A URL in both lists keeps its
// urls.txt tier. Rejected URLs are dropped from found only, so one can still be
// added to urls.txt by hand. The result is sorted by tier and then URL so runs
// are reproducible.
func combineURLs(manual, found, dead, rejected []string) []sourceURL {
	skip := map[string]bool{}
	for _, u := range dead {
		skip[normalizeURL(u)] = true
	}
	var out []sourceURL
	add := func(tier int, urls []string) {
		for _, u := range urls {
			u = strings.TrimSpace(u)
			if key := normalizeURL(u); u != "" && !skip[key] {
				skip[key] = true
				out = append(out, sourceURL{URL: u, Tier: tier})
			}
		}
	}
	add(tierManual, manual)
	for _, u := range rejected {
		skip[normalizeURL(u)] = true
	}
	add(tierFound, found)

	sort.Slice(out, func(i, j int) bool {
		if out[i].Tier != out[j].Tier {
			return out[i].Tier < out[j].Tier
		}
		return out[i].URL < out[j].URL
	})
	return out
}

const appdbURL = "https://api.dbservices.to/v1.7/get_repos/?lang=en&lt=&st=&is_public=1&brand=appdb"

// appdbRepos returns appdb's list of sources. Most apps in repo.json come from
// it, so when it cannot be loaded the last good list is returned with the
// error.
func appdbRepos(ctx context.Context, f *fetch.Client, cache *diskCache, listURL string, now time.Time) ([]string, error) {
	key := normalizeURL(listURL)
	resp, err := f.Get(ctx, listURL, fetch.Options{})
	if err == nil {
		var urls []string
		if urls, err = parseAppdb(resp.Body); err == nil {
			if cerr := cache.success(key, resp.Body, "", "", now); cerr != nil {
				fmt.Println("cache write failed for appdb", cerr)
			}
			return urls, nil
		}
	}
	old, cerr := cache.body(key)
	if cerr != nil {
		return nil, err
	}
	urls, _ := parseAppdb(old)
	return urls, err
}

func parseAppdb(body []byte) ([]string, error) {
	var data struct {
		Data []struct {
			URL string `json:"url"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &data); err != nil {
		return nil, err
	}
	if len(data.Data) == 0 {
		return nil, errors.New("the list is empty")
	}
	urls := make([]string, 0, len(data.Data))
	for _, d := range data.Data {
		urls = append(urls, d.URL)
	}
	return urls, nil
}

// readURLFile reads one URL per line and skips blank lines and # comments.
func readURLFile(path string) ([]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var urls []string
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		if line := strings.TrimSpace(sc.Text()); line != "" && !strings.HasPrefix(line, "#") {
			urls = append(urls, line)
		}
	}
	return urls, sc.Err()
}

// readURLFileOptional is readURLFile, but a missing file is an empty list.
func readURLFileOptional(path string) ([]string, error) {
	urls, err := readURLFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	return urls, err
}

// appendURLFile adds urls to path under a comment.
func appendURLFile(path, comment string, urls []string) error {
	if len(urls) == 0 {
		return nil
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(f, "\n# %s\n%s\n", comment, strings.Join(urls, "\n"))
	return errors.Join(err, f.Close())
}

// normalizeURL returns the key used to spot duplicate source URLs: https,
// lowercase host, no default port, no fragment, and no trailing slash.
func normalizeURL(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return strings.TrimSpace(raw)
	}
	u.Scheme = "https"
	host := strings.ToLower(u.Hostname())
	if p := u.Port(); p != "" && p != "80" && p != "443" {
		host += ":" + p
	}
	u.Host = host
	u.Fragment = ""
	u.Path = strings.TrimRight(u.Path, "/")
	u.RawPath = ""
	return u.String()
}
