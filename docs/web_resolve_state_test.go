package docs

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/1broseidon/ketch/search"
)

func TestProjectWeightStates(t *testing.T) {
	cases := []struct {
		name      string
		proj      *project
		wantState weightState
		wantVal   int
		wantFail  bool
	}{
		{"nil", nil, weightAbsent, -1, false},
		{"absent", &project{key: "empty"}, weightAbsent, -1, false},
		{"unread_repo", &project{key: "gh", repo: repoKey{owner: "a", name: "b"}}, weightUnread, -1, false},
		{"unread_pkg", &project{key: "npm", pkgs: []pkgInfo{{eco: ecoNPM, name: "x"}}}, weightUnread, -1, false},
		{"failed_repo", &project{key: "gh", repoErr: errors.New("403 rate limited")}, weightFailed, -1, true},
		{"failed_pop", &project{key: "npm", popErr: errors.New("502")}, weightFailed, -1, true},
		{"known_stars", &project{key: "gh", info: &repoInfo{stars: 4200}}, weightKnown, 4200, false},
		{"known_gone_zero", &project{key: "gh", repoGone: true}, weightKnown, 0, false},
		{"known_pop", &project{key: "npm", pop: 9001, popKnown: true}, weightKnown, 9001, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := tc.proj.weight()
			if got.state != tc.wantState || got.value != tc.wantVal {
				t.Fatalf("weight() = %+v, want {%d %d}", got, tc.wantState, tc.wantVal)
			}
			if tc.proj != nil && tc.proj.weightUnread() != tc.wantFail {
				t.Fatalf("weightUnread() = %v, want %v", tc.proj.weightUnread(), tc.wantFail)
			}
		})
	}
}

func TestHintDoesNotDismissUnreadRival(t *testing.T) {
	w := NewWeb(nil)
	w.popularity = newPopularityClient(newPkgClient(nil))

	root, _ := parseWebRoot("https://py-foo.example.test/")
	pickProj := &project{
		key:      "pypi:foo",
		pkgs:     []pkgInfo{{eco: ecoPyPI, name: "foo"}},
		exact:    true,
		pop:      5000,
		popKnown: true,
	}
	pick := webMatch{
		root:    root,
		project: pickProj.key,
		proj:    pickProj,
		stars:   pickProj.stars(),
	}

	// Rival in another ecosystem offered its own docs site, and its popularity
	// lookup failed: an ecosystem hint must not silently dismiss it.
	failedRival := &project{
		key:    "npm:foo",
		pkgs:   []pkgInfo{{eco: ecoNPM, name: "foo"}},
		exact:  true,
		popErr: errors.New("npm downloads: status 503"),
	}
	log := &resolveLog{}
	log.consider(pickProj, failedRival)
	log.offer(failedRival.key, true)

	err := w.keylessRivals(libSpec{raw: "foo", name: "foo"}, pick, []webMatch{pick}, log, []ecosystem{ecoPyPI})
	if err == nil {
		t.Fatal("keylessRivals dismissed a rival whose popularity lookup failed when hint was set")
	}
	if failedRival.verdict != verdictRivalUnweighed {
		t.Fatalf("rival verdict = %d, want verdictRivalUnweighed (%d)", failedRival.verdict, verdictRivalUnweighed)
	}

	// Once the rival's weight is known and does not dominate the hinted pick,
	// the hint cleanly settles the contest.
	knownRival := &project{
		key:      "npm:foo",
		pkgs:     []pkgInfo{{eco: ecoNPM, name: "foo"}},
		exact:    true,
		pop:      4000,
		popKnown: true,
	}
	log2 := &resolveLog{}
	log2.consider(pickProj, knownRival)
	log2.offer(knownRival.key, true)
	if err := w.keylessRivals(libSpec{raw: "foo", name: "foo"}, pick, []webMatch{pick}, log2, []ecosystem{ecoPyPI}); err != nil {
		t.Fatalf("keylessRivals rejected hinted pick against known non-dominant rival: %v", err)
	}
}

func TestVersionProbeErrorBlocksLesserPickAndCache(t *testing.T) {
	strongRoot, _ := parseWebRoot("https://strong.example.test/")
	weakRoot, _ := parseWebRoot("https://weak.example.test/")

	// Strong project has 50,000 stars; probing its requested version fails with
	// a transient 502 error. Weak project has 100 stars and serves v2 cleanly.
	f := probeTestFetcher{fn: func(_ context.Context, rawURL string) (RawContent, error) {
		switch rawURL {
		case "https://strong.example.test/v2/", "https://strong.example.test/docs/v2/", "https://strong.example.test/2/":
			return RawContent{}, errors.New("fetching strong v2: status 502")
		case "https://weak.example.test/v2/":
			return RawContent{Body: []byte("<html><head><title>Weak v2</title></head><body><h1>Weak v2</h1></body></html>"), ContentType: "text/html", URL: rawURL}, nil
		default:
			return RawContent{}, fmt.Errorf("status 404: %w", ErrNotFound)
		}
	}}
	w := NewWeb(f)

	strongProj := &project{key: "github:org/strong", info: &repoInfo{stars: 50000}}
	weakProj := &project{key: "github:org/weak", info: &repoInfo{stars: 100}}
	strongMatch := webMatch{
		root:    strongRoot,
		project: strongProj.key,
		proj:    strongProj,
		stars:   strongProj.stars(),
		prof: &siteProfile{
			served: strongRoot.u,
			links:  []siteLink{{url: mustURL(t, "https://strong.example.test/v2/"), text: "v2"}},
		},
	}
	weakMatch := webMatch{
		root:    weakRoot,
		project: weakProj.key,
		proj:    weakProj,
		stars:   weakProj.stars(),
		prof: &siteProfile{
			served: weakRoot.u,
			links:  []siteLink{{url: mustURL(t, "https://weak.example.test/v2/"), text: "v2"}},
		},
	}

	log := &resolveLog{}
	log.consider(strongProj, weakProj)
	res := &resolution{w: w, spec: libSpec{raw: "demo@2", name: "demo", version: "2"}, log: log}

	kept, err := res.finish(context.Background(), []webMatch{strongMatch, weakMatch})
	if err != nil {
		t.Fatalf("finish: %v", err)
	}
	if len(kept) != 1 || kept[0].project != weakProj.key {
		t.Fatalf("kept = %v, want only weak match surviving version probe", kept)
	}
	if strongProj.verdict != verdictVersionFailed {
		t.Fatalf("strongProj.verdict = %d, want verdictVersionFailed (%d)", strongProj.verdict, verdictVersionFailed)
	}
	if log.complete() {
		t.Fatal("log.complete() = true after upstream version probe failure, want false")
	}
	if _, err := answerPastFailures(res.spec, kept[0], kept, log); err == nil {
		t.Fatal("answerPastFailures handed pick to lesser project despite stronger project's version-probe error")
	}
}

type memResCache struct {
	Fetcher
	entries map[string]string
}

func (m *memResCache) GetResolution(key string) (string, bool) {
	v, ok := m.entries[key]
	return v, ok
}

func (m *memResCache) PutResolution(key, value string) {
	m.entries[key] = value
}

func TestResolutionCacheAdmissionAndRoundTrip(t *testing.T) {
	cache := &memResCache{Fetcher: newWebHTTPFetcher(), entries: map[string]string{}}
	w := NewWeb(cache)
	w.sites = siteSearchFunc(func(context.Context, string, int) ([]search.Result, error) {
		return nil, errors.New("search provider 503")
	})

	// Auxiliary search failure marks the resolution incomplete so it is not cached.
	log := &resolveLog{}
	_ = w.lastResortSearchLogged(context.Background(), "demo", log)
	if log.complete() {
		t.Fatal("log.complete() = true after failed lastResortSearch, want false")
	}

	// A clean complete resolution round-trips with identical weight and metadata.
	root, _ := parseWebRoot("https://demo.example.test/docs/")
	spec := libSpec{eco: ecoNPM, name: "demo", version: "2"}
	key := resolutionKey(spec, false, true, []ecosystem{ecoNPM})
	want := webMatch{
		root:     root,
		version:  "2",
		title:    "Demo Docs",
		packages: []string{"npm:demo"},
		project:  "npm:demo",
		trust:    0.9,
		stars:    12345,
	}
	w.storeResolution(key, want)
	got, ok := w.loadResolution(key)
	if !ok {
		t.Fatal("loadResolution missed stored key")
	}
	if got.root.String() != want.root.String() || got.version != want.version || got.stars != want.stars || got.project != want.project {
		t.Fatalf("warm resolution = %+v, want %+v", got, want)
	}
}
