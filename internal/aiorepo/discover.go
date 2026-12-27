package aiorepo

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/RagingEnby/AioRepo/internal/fetch"
)

// Discovery searches GitHub for source files, keeps the ones that parse with
// at least one installable app, looks up the stars and activity of the repo
// that hosts each one, and queues them in candidates.json for a security
// audit. It never adds a source to the scrape. It needs GITHUB_TOKEN, since
// code search requires authentication.

// discoverQueries are GitHub code search queries. Each returns at most 1000
// results, so the AltStore query is split by file name.
var discoverQueries = func() []string {
	alt := `"bundleIdentifier" "downloadURL" "apps" extension:json`
	q := []string{alt}
	for _, name := range []string{"source.json", "apps.json", "altstore.json", "repo.json", "altsource.json", "sidestore.json", "app-repo.json", "store.json"} {
		q = append(q, alt+" filename:"+name)
	}
	return append(q, `"META" "repoName" "bundleID" extension:json`)
}()

// codeSearchPause keeps code search under its limit of 10 requests a minute.
const codeSearchPause = 7 * time.Second

type githubClient struct {
	token string
	http  *http.Client
}

func (g *githubClient) get(ctx context.Context, path string, params url.Values, out any) error {
	u := "https://api.github.com" + path
	if len(params) > 0 {
		u += "?" + params.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("Authorization", "Bearer "+g.token)
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	resp, err := g.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return &fetch.HTTPError{Status: resp.StatusCode}
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

// rawURL is the raw.githubusercontent.com address of a file on the default
// branch.
func rawURL(repo, path string) string {
	u := url.URL{Scheme: "https", Host: "raw.githubusercontent.com", Path: "/" + repo + "/HEAD/" + path}
	return u.String()
}

// searchCode returns the files read so far along with any error.
func (g *githubClient) searchCode(ctx context.Context, query string) ([]candidate, error) {
	var out []candidate
	for page := 1; page <= 10; page++ {
		var res struct {
			Items []struct {
				Path       string `json:"path"`
				Repository struct {
					FullName string `json:"full_name"`
				} `json:"repository"`
			} `json:"items"`
		}
		params := url.Values{"q": {query}, "per_page": {"100"}, "page": {fmt.Sprint(page)}}
		if err := fetch.Wait(ctx, codeSearchPause); err != nil {
			return out, err
		}
		if err := g.get(ctx, "/search/code", params, &res); err != nil {
			return out, err
		}
		for _, it := range res.Items {
			out = append(out, candidate{URL: rawURL(it.Repository.FullName, it.Path), Repo: it.Repository.FullName})
		}
		if len(res.Items) < 100 {
			break
		}
	}
	return out, nil
}

// topicFiles lists the .json files at the root of repos tagged with the
// altstore-source topic.
func (g *githubClient) topicFiles(ctx context.Context) ([]candidate, error) {
	var res struct {
		Items []struct {
			FullName string `json:"full_name"`
		} `json:"items"`
	}
	if err := g.get(ctx, "/search/repositories", url.Values{"q": {"topic:altstore-source"}, "per_page": {"100"}}, &res); err != nil {
		return nil, err
	}
	var out []candidate
	for _, repo := range res.Items {
		var files []struct {
			Name string `json:"name"`
			Type string `json:"type"`
		}
		if err := g.get(ctx, "/repos/"+repo.FullName+"/contents/", nil, &files); err != nil {
			fmt.Fprintf(os.Stderr, "warning: files of %s: %v\n", repo.FullName, err)
			continue
		}
		for _, f := range files {
			if f.Type == "file" && strings.HasSuffix(strings.ToLower(f.Name), ".json") {
				out = append(out, candidate{URL: rawURL(repo.FullName, f.Name), Repo: repo.FullName})
			}
		}
	}
	return out, nil
}

type repoInfo struct {
	Stars    int    `json:"stargazers_count"`
	Fork     bool   `json:"fork"`
	Archived bool   `json:"archived"`
	PushedAt string `json:"pushed_at"`
}

// repoFacts fills in stars and activity for each candidate's repo, with one
// request per repo. The Actions GITHUB_TOKEN allows 1000 an hour.
func repoFacts(ctx context.Context, g *githubClient, cs []candidate) {
	byRepo := map[string][]int{}
	for i, c := range cs {
		byRepo[c.Repo] = append(byRepo[c.Repo], i)
	}
	var wg sync.WaitGroup
	sem := make(chan struct{}, 8)
	for repo, idx := range byRepo {
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			var info repoInfo
			if err := g.get(ctx, "/repos/"+repo, nil, &info); err != nil {
				fmt.Fprintf(os.Stderr, "warning: repo %s: %v\n", repo, err)
				return
			}
			for _, i := range idx {
				cs[i].Stars, cs[i].Fork, cs[i].Archived, cs[i].PushedAt = info.Stars, info.Fork, info.Archived, info.PushedAt
			}
		}()
	}
	wg.Wait()
}

func runDiscover(ctx context.Context) error {
	token := os.Getenv("GITHUB_TOKEN")
	if token == "" {
		return fmt.Errorf("GITHUB_TOKEN is not set")
	}
	g := &githubClient{token: token, http: &http.Client{Timeout: 30 * time.Second}}

	known, err := knownSources()
	if err != nil {
		return err
	}
	queued, err := loadCandidates(candidatesFile)
	if err != nil {
		return err
	}
	inQueue := map[string]bool{}
	for _, c := range queued {
		inQueue[normalizeURL(c.URL)] = true
	}

	seen := map[string]bool{}
	var found []candidate
	add := func(cs []candidate) {
		for _, c := range cs {
			if k := normalizeURL(c.URL); !known[k] && !seen[k] {
				seen[k] = true
				found = append(found, c)
			}
		}
	}
	failed := 0
	for _, q := range discoverQueries {
		cs, err := g.searchCode(ctx, q)
		if err != nil {
			failed++
			fmt.Fprintf(os.Stderr, "warning: search %q: %v\n", q, err)
		}
		fmt.Printf("search %q: %d files\n", q, len(cs))
		add(cs)
	}
	if cs, err := g.topicFiles(ctx); err != nil {
		fmt.Fprintf(os.Stderr, "warning: topic search: %v\n", err)
	} else {
		fmt.Printf("topic altstore-source: %d files\n", len(cs))
		add(cs)
	}
	fmt.Println("FOUND:", len(found))

	// Only new files need the slow fetch. Queued ones just get fresh facts.
	var fresh, again []candidate
	for _, c := range found {
		if inQueue[normalizeURL(c.URL)] {
			again = append(again, c)
		} else {
			fresh = append(fresh, c)
		}
	}
	valid := validateSources(ctx, fetch.New(), fresh)
	fmt.Println("NEW AND VALID:", len(valid))
	all := append(valid, again...)
	repoFacts(ctx, g, all)
	added, err := mergeCandidates(candidatesFile, all, known, time.Now())
	if err != nil {
		return err
	}
	fmt.Printf("QUEUED %d new candidates in %s\n", added, candidatesFile)
	// Fail last, so the workflow can still commit what the topic search found.
	if failed == len(discoverQueries) {
		return fmt.Errorf("all %d code searches failed or stopped early", failed)
	}
	return nil
}

// validateSources returns the candidates that parse and have at least one
// installable, non-PAL app.
func validateSources(ctx context.Context, f *fetch.Client, cs []candidate) []candidate {
	p := newParser(time.Now(), nil)
	ok := make([]bool, len(cs))
	var wg sync.WaitGroup
	for i, c := range cs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ok[i] = checkOne(ctx, f, p, c.URL, false, nil, nil).Installable > 0
		}()
	}
	wg.Wait()
	var out []candidate
	for i, c := range cs {
		if ok[i] {
			out = append(out, c)
		}
	}
	return out
}
