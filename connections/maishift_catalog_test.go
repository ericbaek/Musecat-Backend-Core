package connections

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const (
	maiCatalogTestKey = "synthetic-catalog-key"
	maiTestCover      = "https://maimai.sega.jp/storage/images/maimai/jacket/ghost-1.png"
	maiTestSongs      = `{"region":"intl","version":20,"songs":[
	{"id":9,"title":"Synthetic track","artist":"Demo artist","version":0,"jacketUrl":"` + maiTestCover + `","naUnavailable":false,"charts":[
		{"id":43,"difficulty":"MASTER","level":"14+","internalLevel":148,"internalLevelSource":"estimated"},
		{"id":42,"difficulty":"EXPERT","level":"12","internalLevel":124,"internalLevelSource":"community"}
	]},
	{"id":10,"artist":null,"version":20,"jacketUrl":null,"naUnavailable":true,"charts":[
		{"id":44,"difficulty":"BASIC","level":"2","internalLevel":20,"internalLevelSource":"maishift"}
	]}
	]}`
	maiTestVersions = `{"region":"intl","latestVersion":20,"versions":[{"id":0,"name":"Original"},{"id":20,"name":"Latest"}]}`
	maiTestStats    = `{"region":"intl","chartId":42,"computedAt":"2025-01-02T03:04:05.123Z","coarse":[
	{"from":13000,"to":13500,"players":12,"suppressed":false,"counts":{"LT_94":1,"AAA":1,"S":1,"S_PLUS":1,"SS":1,"SS_PLUS":1,"SSS":2,"SSS_PLUS_WITHOUT_AP":2,"ALL_PERFECT_PLUS":1,"FULL_COMBO":4,"FULL_COMBO_PLUS":3,"ALL_PERFECT":2}},
	{"from":13500,"to":14000,"players":7,"suppressed":true,"counts":{"private":77}},
	{"from":14000,"to":14250,"players":4,"suppressed":false,"counts":{"private":99}},
	{"from":16750,"to":17000,"players":null,"suppressed":true,"counts":null}
	],"fine":[{"private":444}]}`
)

type maiCatalogRT func(*http.Request) (*http.Response, error)

func (f maiCatalogRT) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func maiCatalogTestManager(t *testing.T, reply func(string) (int, string)) (*Manager, Provider, *atomic.Int64) {
	t.Helper()
	var calls atomic.Int64
	rt := maiCatalogRT(func(r *http.Request) (*http.Response, error) {
		calls.Add(1)
		if r.URL.Scheme != "https" || r.URL.Host != "maimai.shiftpsh.com" || r.URL.User != nil || r.Method != http.MethodGet ||
			r.Body != nil || r.Header.Get("X-API-Key") != maiCatalogTestKey || r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" ||
			strings.Contains(r.URL.String(), maiCatalogTestKey) {
			t.Error("invalid public-data credential or destination")
		}
		if _, ok := r.Context().Deadline(); !ok {
			t.Error("request without deadline")
		}
		status, body := reply(r.URL.RequestURI())
		if status == 0 {
			return nil, errors.New(maiCatalogTestKey)
		}
		headers := http.Header{}
		headers.Set("Content-Type", "application/json; charset=utf-8")
		headers.Set("Location", "https://other.invalid/redirect")
		headers.Set("Retry-After", "87")
		return &http.Response{StatusCode: status, Header: headers, Body: io.NopCloser(strings.NewReader(body)), ContentLength: -1, Request: r}, nil
	})
	m := &Manager{client: &http.Client{Transport: rt}}
	p := Provider{ID: "maishift", Adapter: "maishift", Region: "intl", ClientSecret: maiCatalogTestKey}
	return m, p, &calls
}

func maiCatalogReply(uri string) (int, string) {
	switch uri {
	case "/api/v1/songs?region=intl":
		return 200, maiTestSongs
	case "/api/v1/versions?region=intl":
		return 200, maiTestVersions
	case "/api/v1/charts/42/distribution":
		return 200, maiTestStats
	default:
		return 404, ""
	}
}

func TestMaiCatalogMetadata(t *testing.T) {
	ctx := context.Background()
	m, p, calls := maiCatalogTestManager(t, maiCatalogReply)
	now := time.Now()
	m.maiCatalog.now = func() time.Time { return now }
	if data, err := m.maishiftMetadata(ctx, p, false); data != nil || err != nil || calls.Load() != 0 {
		t.Fatal("cache-only miss fetched data")
	}
	for _, allow := range []bool{true, false, true} {
		all, err := m.maishiftMetadata(ctx, p, allow)
		if err != nil || len(all) != 3 {
			t.Fatalf("bad catalogue: %v", err)
		}
		for _, id := range []int64{42, 43} {
			info := all[id]
			if info.SongID != 9 || info.Artist != "Demo artist" || info.VersionName != "Original" || info.JacketURL != maiTestCover || len(info.Charts) != 2 ||
				info.Charts[0] != (MaiCatalogChart{ChartID: 42, Difficulty: "EXPERT", Level: "12", InternalLevel: 124}) ||
				info.Charts[1] != (MaiCatalogChart{ChartID: 43, Difficulty: "MASTER", Level: "14+", InternalLevel: 148, Estimated: true}) {
				t.Fatalf("missing song or sibling data: %+v", info)
			}
		}
		if all[44].Artist != "" || all[44].JacketURL != "" || all[44].VersionName != "Latest" || all[44].Charts[0].Estimated {
			t.Fatal("bad optional fields")
		}
	}
	if calls.Load() != 2 || m.client.CheckRedirect != nil {
		t.Fatal("unnecessary calls or client mutation")
	}
	now = now.Add(6 * time.Hour)
	if all, err := m.maishiftMetadata(ctx, p, false); err != nil || all != nil || calls.Load() != 2 {
		t.Fatal("expired catalogue served or refetched")
	}
	if _, err := m.maishiftMetadata(ctx, p, true); err != nil || calls.Load() != 4 {
		t.Fatal("catalogue not renewed")
	}
}

func TestMaiCatalogRegions(t *testing.T) {
	m, p, calls := maiCatalogTestManager(t, func(uri string) (int, string) {
		for _, region := range []string{"intl", "jp", "na"} {
			if strings.HasSuffix(uri, "?region="+region) {
				status, body := maiCatalogReply(strings.TrimSuffix(uri, region) + "intl")
				return status, strings.ReplaceAll(body, "intl", region)
			}
		}
		return 404, ""
	})
	for _, region := range []string{"intl", "na", "jp"} {
		p.Region = region
		all, err := m.maishiftMetadata(context.Background(), p, true)
		if err != nil || all[42].SongID != 9 {
			t.Fatalf("wrong regional lookup: %v", err)
		}
		if _, ok := all[44]; ok == (region == "na") {
			t.Fatal("regional NA exclusion lost")
		}
	}
	if calls.Load() != 6 {
		t.Fatal("incorrect cross-region cache reuse")
	}
}

func TestMaiCatalogUnsafeImage(t *testing.T) {
	for _, u := range []string{
		"http://maimai.sega.jp/storage/images/maimai/jacket/cover.png",
		strings.Replace(maiTestCover, ".jp/", ".jp.invalid/", 1),
		strings.Replace(maiTestCover, ".jp/", ".jp@invalid.test/", 1),
		strings.Replace(maiTestCover, ".jp/", ".jp:443/", 1),
		strings.Replace(maiTestCover, "/jacket/", "/jacket/%2F", 1),
		strings.Replace(maiTestCover, "/jacket/", "/jacket/../", 1),
		maiTestCover + ".svg", maiTestCover + "?query", maiTestCover + "#ref",
	} {
		m, p, calls := maiCatalogTestManager(t, func(uri string) (int, string) {
			code, body := maiCatalogReply(uri)
			return code, strings.Replace(body, maiTestCover, u, 1)
		})
		data, err := m.maishiftMetadata(context.Background(), p, true)
		if err != nil || data[42].JacketURL != "" || calls.Load() != 2 {
			t.Fatalf("unsafe jacket accepted or fetched: %q", u)
		}
	}
}

func TestMaiCatalogDistribution(t *testing.T) {
	ctx := context.Background()
	m, p, calls := maiCatalogTestManager(t, maiCatalogReply)
	now := time.Now()
	m.maiCatalog.now = func() time.Time { return now }
	if data, err := m.maishiftDistribution(ctx, p, 42, false); err != nil || data != nil || calls.Load() != 0 {
		t.Fatal("read through cache miss")
	}
	for _, allow := range []bool{true, false, true} {
		dist, err := m.maishiftDistribution(ctx, p, 42, allow)
		if err != nil || dist == nil || len(dist.Bands) != 4 || dist.ComputedAt != "2025-01-02T03:04:05.123Z" {
			t.Fatal("bad distribution", err)
		}
		first := dist.Bands[0]
		if first.From != 13000 || first.To != 13500 || first.Suppressed || first.Players == nil || *first.Players != 12 || len(first.Counts) != 12 ||
			first.Counts["SSS_PLUS_WITHOUT_AP"] != 2 || first.Counts["FULL_COMBO"] != 4 || first.Counts["ALL_PERFECT_PLUS"] != 1 {
			t.Fatalf("scores were merged or inferred: %+v", first)
		}
		for _, b := range dist.Bands[1:] {
			if !b.Suppressed || b.Players != nil || b.Counts != nil {
				t.Fatal("exposed suppressed data")
			}
		}
		wire, _ := json.Marshal(dist)
		for _, forbidden := range []string{"private", "fine", "chartId", "region", maiCatalogTestKey} {
			if strings.Contains(string(wire), forbidden) {
				t.Fatal("unapproved distribution data")
			}
		}
		if !strings.Contains(string(wire), `"players":null,"suppressed":true,"counts":null`) {
			t.Fatal("suppressed counts must be null")
		}
	}
	now = now.Add(time.Hour)
	if d, err := m.maishiftDistribution(ctx, p, 42, false); err != nil || d != nil || calls.Load() != 1 {
		t.Fatal("expired distribution served or refetched")
	}
	if _, err := m.maishiftDistribution(ctx, p, 42, true); err != nil || calls.Load() != 2 {
		t.Fatal("distribution not renewed")
	}
	p.Region = "jp"
	if d, err := m.maishiftDistribution(ctx, p, 42, true); d != nil || err == nil || calls.Load() != 3 {
		t.Fatal("foreign-region distribution exposed")
	}
}

func TestMaiCatalogInvalidBodies(t *testing.T) {
	for _, tc := range []struct{ path, old, new string }{
		{"songs", `"intl"`, `"jp"`},
		{"songs", `"id":42`, `"id":43`},
		{"songs", `"id":44`, `"id":42`},
		{"songs", `"id":44`, `"id":2147483648`},
		{"songs", `"id":10`, `"id":9`},
		{"songs", `"internalLevel":148`, `"internalLevel":null`},
		{"songs", `"internalLevel":148`, `"internalLevel":9007199254740992`},
		{"songs", "EXPERT", "MASTER"},
		{"songs", "community", "unknown"},
		{"songs", "14+", "16+"},
		{"versions", `"intl"`, `"jp"`},
		{"versions", `"latestVersion":20`, `"latestVersion":19`},
		{"versions", `"id":0`, `"id":20`},
		{"distribution", `"chartId":42`, `"chartId":43`},
		{"distribution", "2025-01-02", "2999-01-02"},
		{"distribution", "13500", "13450"},
		{"distribution", `"FULL_COMBO":4`, `"FULL_COMBO":7`},
		{"distribution", `"AAA":1`, `"AAA":-1`},
		{"distribution", `"AAA":1`, `"AAA":null`},
		{"distribution", `"AAA":1`, `"AAA":4`},
		{"distribution", `"AAA":1`, `"secret":1`},
		{"distribution", `"suppressed":false`, `"suppressed":true,"Suppressed":false`},
		{"distribution", `"coarse"`, `"coarse":[],"coarse"`},
		{"distribution", `"suppressed":false`, `"malformed":false`},
		{"distribution", `"coarse"`, `"unknown"`},
	} {
		t.Run(tc.path+"-"+tc.old, func(t *testing.T) {
			m, p, _ := maiCatalogTestManager(t, func(uri string) (int, string) {
				code, body := maiCatalogReply(uri)
				if strings.Contains(uri, tc.path) {
					if !strings.Contains(body, tc.old) {
						t.Fatal("missing synthetic value")
					}
					body = strings.Replace(body, tc.old, tc.new, 1)
				}
				return code, body
			})
			ctx := context.Background()
			if tc.path == "distribution" {
				if d, err := m.maishiftDistribution(ctx, p, 42, true); d != nil || !errors.Is(err, errMaishiftData) {
					t.Fatal("unvalidated distribution")
				}
			} else if data, err := m.maishiftMetadata(ctx, p, true); data != nil || !errors.Is(err, errMaishiftData) {
				t.Fatal("unvalidated catalogue")
			}
		})
	}
}

func TestMaiCatalogRequestBounds(t *testing.T) {
	ctx := context.Background()
	m, p, calls := maiCatalogTestManager(t, maiCatalogReply)
	for _, id := range []int64{-1, 0, 1 << 31} {
		if _, err := m.maishiftDistribution(ctx, p, id, true); err == nil {
			t.Fatal("accepted invalid chart ID")
		}
	}
	for _, bad := range []Provider{
		{ID: "other", Adapter: "maishift", Region: "intl", ClientSecret: maiCatalogTestKey},
		{ID: "maishift", Adapter: "other", Region: "jp", ClientSecret: maiCatalogTestKey},
		{ID: "maishift", Adapter: "maishift", Region: "na&x=1", ClientSecret: maiCatalogTestKey},
		{ID: "maishift", Adapter: "maishift", Region: "na", ClientSecret: "bad\nkey"},
	} {
		if _, err := m.maishiftMetadata(ctx, bad, true); err == nil {
			t.Fatal("accepted invalid provider")
		}
	}
	if calls.Load() != 0 {
		t.Fatal("network call with invalid input")
	}
	for _, status := range []int{0, 200, 302, 401, 403, 404, 500} {
		m, p, calls := maiCatalogTestManager(t, func(string) (int, string) {
			body := maiCatalogTestKey
			if status == 200 {
				body = maiTestStats + strings.Repeat(" ", maiSmallResponseLimit)
			}
			return status, body
		})
		for i := 0; i < 2; i++ {
			d, err := m.maishiftDistribution(ctx, p, 42, true)
			if d != nil || !errors.Is(err, errMaishiftData) || strings.Contains(err.Error(), maiCatalogTestKey) {
				t.Fatal("unsafe response or credential leak")
			}
		}
		if d, err := m.maishiftDistribution(ctx, p, 42, false); d != nil || err != nil || calls.Load() != 1 {
			t.Fatal("retry, redirect or exposed provider failure")
		}
	}
}

func TestMaiCatalogSharedBudget(t *testing.T) {
	ctx := context.Background()
	m, p, calls := maiCatalogTestManager(t, func(uri string) (int, string) {
		var id int64
		if _, err := fmt.Sscanf(uri, "/api/v1/charts/%d/distribution", &id); err == nil {
			return 200, strings.Replace(maiTestStats, `"chartId":42`, fmt.Sprintf(`"chartId":%d`, id), 1)
		}
		return maiCatalogReply(uri)
	})
	now := time.Now()
	m.maiCatalog.now = func() time.Time { return now }
	if _, err := m.maishiftMetadata(ctx, p, true); err != nil {
		t.Fatal(err)
	}
	for id := int64(1); id <= 8; id++ {
		if _, err := m.maishiftDistribution(ctx, p, id, true); err != nil {
			t.Fatal(err)
		}
	}
	var limited *maishiftRateLimitError
	if _, err := m.maishiftDistribution(ctx, p, 9, true); !errors.As(err, &limited) || limited.RetryAfter != 5*time.Second || calls.Load() != 10 {
		t.Fatal("shared local budget ignored")
	}
	now = now.Add(5 * time.Second)
	if _, err := m.maishiftDistribution(ctx, p, 9, true); err != nil || calls.Load() != 11 {
		t.Fatal("local credit not replenished")
	}
}

func TestMaiCatalogRetryAfter(t *testing.T) {
	ctx := context.Background()
	m, p, calls := maiCatalogTestManager(t, func(uri string) (int, string) {
		if strings.Contains(uri, "versions") {
			return 429, maiCatalogTestKey
		}
		return maiCatalogReply(uri)
	})
	now := time.Now()
	m.maiCatalog.now = func() time.Time { return now }
	var limited *maishiftRateLimitError
	if data, err := m.maishiftMetadata(ctx, p, true); data != nil || !errors.As(err, &limited) || limited.RetryAfter != 87*time.Second {
		t.Fatal("lost provider cooldown")
	}
	now = now.Add(70 * time.Second)
	if d, err := m.maishiftDistribution(ctx, p, 42, true); d != nil || !errors.As(err, &limited) || limited.RetryAfter != 17*time.Second || calls.Load() != 2 {
		t.Fatal("fetched during shared cooldown")
	}
	now = now.Add(17 * time.Second)
	if _, err := m.maishiftDistribution(ctx, p, 42, true); err != nil || calls.Load() != 3 {
		t.Fatal("failed to resume after provider cooldown")
	}
}

func TestMaiCatalogRemoteBudget(t *testing.T) {
	ctx := context.Background()
	m, p, calls := maiCatalogTestManager(t, maiCatalogReply)
	now := time.Now()
	m.maiCatalog.now = func() time.Time { return now }
	original := m.client.Transport
	m.client.Transport = maiCatalogRT(func(r *http.Request) (*http.Response, error) {
		result, err := original.RoundTrip(r)
		if result != nil {
			result.Header.Set("X-RateLimit-Remaining", "4")
		}
		return result, err
	})
	if _, err := m.maishiftDistribution(ctx, p, 42, true); err != nil {
		t.Fatal(err)
	}
	var limited *maishiftRateLimitError
	if _, err := m.maishiftMetadata(ctx, p, true); !errors.As(err, &limited) || limited.RetryAfter != 9*time.Second || calls.Load() != 1 {
		t.Fatal("the shared app's remaining budget was ignored")
	}
	now = now.Add(9 * time.Second)
	if _, err := m.maishiftMetadata(ctx, p, true); err != nil || calls.Load() != 3 {
		t.Fatal("provider credit not replenished")
	}
}

func TestMaiCatalogSingleFlight(t *testing.T) {
	ctx := context.Background()
	begun, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	m, p, calls := maiCatalogTestManager(t, func(uri string) (int, string) {
		once.Do(func() { close(begun) })
		<-release
		return maiCatalogReply(uri)
	})
	var workers sync.WaitGroup
	for i := 0; i < 16; i++ {
		workers.Add(1)
		go func() {
			defer workers.Done()
			data, err := m.maishiftMetadata(ctx, p, true)
			if err != nil || len(data) != 3 {
				t.Error("incomplete concurrent response", err)
			}
		}()
	}
	<-begun
	cacheCtx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	data, err := m.maishiftMetadata(cacheCtx, p, false)
	close(release)
	workers.Wait()
	if data != nil || err != nil || calls.Load() != 2 {
		t.Fatal("public cache read waited or fetched more than once")
	}
}

func TestMaiCatalogCapacity(t *testing.T) {
	now := time.Now()
	c := maishiftCatalogCache{entries: map[maiCatalogKey]*maiCatalogEntry{}}
	c.entries[maiCatalogKey{"intl", 0}] = &maiCatalogEntry{expires: now.Add(time.Hour)}
	for n := 1; n <= maiDistributionCapacity; n++ {
		c.entries[maiCatalogKey{"intl", int64(n)}] = &maiCatalogEntry{expires: now.Add(time.Duration(n) * time.Minute)}
	}
	if !c.makeRoom(now) || c.entries[maiCatalogKey{"intl", 1}] != nil || len(c.entries) != maiDistributionCapacity || c.entries[maiCatalogKey{"intl", 0}] == nil {
		t.Fatal("cache overflow or wrong eviction")
	}
}
