package aiorepo

import (
	"encoding/json"
	"os"
	"sync"
	"time"
)

// seenFile records when each app, and each version from a dateless format,
// first appeared. It is committed so the dates survive a lost CI cache.
const seenFile = "state/seen.json"

type seenState struct {
	mu sync.Mutex
	// Apps maps a bundle ID to the day it first appeared in repo.json
	// (YYYY-MM-DD). An empty day means the app was there before tracking
	// began.
	Apps map[string]string `json:"apps"`
	// Versions maps "bundleID@version" to an RFC 3339 time, for formats
	// without version dates.
	Versions map[string]string `json:"versions"`
}

func loadSeen(path string) (*seenState, error) {
	s := &seenState{Apps: map[string]string{}, Versions: map[string]string{}}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(data, s); err != nil {
		return nil, err
	}
	if s.Apps == nil {
		s.Apps = map[string]string{}
	}
	if s.Versions == nil {
		s.Versions = map[string]string{}
	}
	return s, nil
}

// versionDate returns when bundleID@version was first seen, recording now
// if it is new.
func (s *seenState) versionDate(now time.Time) func(bundleID, version string) time.Time {
	return func(bundleID, version string) time.Time {
		key := bundleID + "@" + version
		s.mu.Lock()
		defer s.mu.Unlock()
		if t, err := time.Parse(time.RFC3339, s.Versions[key]); err == nil {
			return t.In(localTZ)
		}
		t := now.In(localTZ)
		s.Versions[key] = t.Format(time.RFC3339)
		return t
	}
}

// markApps records today's date for every app not seen before.
func (s *seenState) markApps(apps []*App, now time.Time) {
	day := now.Format(time.DateOnly)
	for _, a := range apps {
		if _, ok := s.Apps[a.BundleIdentifier]; !ok {
			s.Apps[a.BundleIdentifier] = day
		}
	}
}

func (s *seenState) save(path string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return writeJSON(path, s)
}
