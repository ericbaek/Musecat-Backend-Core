package connections

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"
)

const (
	maiAPIKey  = "synthetic-app-key"
	maiToken   = "synthetic-access-token"
	maiSubject = "synthetic-player-id"
	maiSync    = "2025-07-01T12:34:56.000Z"
)

// Only synthetic HTTP responses. No network listener, accounts or live data.
type maiReply struct {
	path, body string
	status     int
	retry      string
}

func maiReplies(region string) []maiReply {
	head := fmt.Sprintf(`"handle":"가상","region":%q`, region)
	public := fmt.Sprintf(`{%s,"profile":{"syncedAt":%q,"name":"in-game-name","rating":15342,"classRank":"SSS2","courseRank":"SHIN_DAN_10","stars":9,"playCount":{"total":502,"current":89}}}`, head, maiSync)
	me := strings.Replace(public, `{"handle"`, `{"playerId":"`+maiSubject+`","handle"`, 1)
	me = strings.Replace(me, `"rating":15342`, `"rating":15342,"friendCode":"private-friend-code","iconUrl":"private-icon"`, 1)
	charts := make([]string, 0, 7)
	for id := 1; id <= 7; id++ {
		charts = append(charts, fmt.Sprintf(`{"chartId":%d,"title":"Sample %d","type":"DX","difficulty":"MASTER","level":"14+","internalLevel":147,"achievement":1005000,"combo":"FULL_COMBO","sync":"FULL_SYNC_PLUS","dxScore":3456,"dxScoreMax":3500,"rating":%d,"ratingAccurate":true}`, id, id, 300+id))
	}
	records := fmt.Sprintf(`{%s,"version":13,"syncedAt":%q,"records":[%s],"best":{"new":[6,4,2],"old":[5,3,1]}}`, head, maiSync, strings.Join(charts, ","))
	profile := "/profiles/" + url.PathEscape("가상")
	return []maiReply{{path: "/me", body: me}, {path: "/me/records", body: records}, {path: profile, body: public}, {path: profile + "/records", body: records}, {path: "/me", body: me}}
}

type maiTransport func(*http.Request) (*http.Response, error)

func (f maiTransport) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func maiRun(t *testing.T, region string, replies []maiReply) (RecordEnvelope, error) {
	t.Helper()
	step := 0
	client := &http.Client{Transport: maiTransport(func(req *http.Request) (*http.Response, error) {
		if step >= len(replies) {
			t.Fatal("unexpected fetch or retry")
		}
		reply := replies[step]
		step++
		if req.Method != "GET" || req.URL.Scheme != "https" || req.URL.Host != "maimai.shiftpsh.com" || req.URL.EscapedPath() != "/api/v1"+reply.path || req.URL.RawQuery != "region="+region || req.URL.User != nil || req.Body != nil {
			t.Fatalf("unexpected request at step %d", step)
		}
		auth := ""
		if reply.path == "/me" || reply.path == "/me/records" {
			auth = "Bearer " + maiToken
		}
		if req.Header.Get("Authorization") != auth || req.Header.Get("X-API-Key") != maiAPIKey || req.Header.Get("Cookie") != "" || req.Header.Get("Cache-Control") != "no-cache" {
			t.Fatalf("incorrect credential scope or caching at step %d", step)
		}
		if _, ok := req.Context().Deadline(); !ok {
			t.Fatal("unbounded request")
		}
		if reply.status < 0 {
			return nil, errors.New(maiToken + maiAPIKey + maiSubject)
		}
		if reply.status == 0 {
			reply.status = 200
		}
		h := make(http.Header)
		h.Set("Content-Type", "application/json; charset=utf-8")
		h.Set("Retry-After", reply.retry)
		if reply.status == 302 {
			h.Set("Location", "https://other.example/secret")
		}
		return &http.Response{StatusCode: reply.status, Header: h, ContentLength: -1, Body: io.NopCloser(strings.NewReader(reply.body)), Request: req}, nil
	})}
	e, err := fetchMaishift(context.Background(), client, maiAPIKey, maiToken, maiSubject, region)
	if step != len(replies) {
		t.Fatalf("got %d calls, want %d", step, len(replies))
	}
	if client.CheckRedirect != nil {
		t.Fatal("mutated shared caller client")
	}
	data, _ := json.Marshal(e)
	for _, s := range []string{maiAPIKey, maiToken, maiSubject, "private-friend-code", "private-icon", "in-game-name", "가상", "https://", "chartId", "highlights"} {
		if strings.Contains(string(data), s) || err != nil && strings.Contains(err.Error(), s) {
			t.Fatal("leaked account or secret")
		}
	}
	return e, err
}

func TestMaishiftAdapterPublicProjection(t *testing.T) {
	for _, region := range []string{"intl", "jp", "na"} {
		t.Run(region, func(t *testing.T) {
			e, err := maiRun(t, region, maiReplies(region))
			if err != nil {
				t.Fatal(err)
			}
			if e.Visibility != "public" || e.Service != "maimai" || e.Source.Name != "maishift" || e.RecentPlays != nil || e.Player != nil || e.UpdatedAt.Format(time.RFC3339) != "2025-07-01T12:34:56Z" {
				t.Fatal("incorrect identity, source or timestamp projection")
			}
			if len(e.Fields) != 24 || e.Fields[0].Key != "region" || e.Fields[0].Value != region || e.Fields[1].Key != "rating" || fmt.Sprint(e.Fields[1].Value) != "15342" {
				t.Fatal("missing rating or region")
			}
			if !slices.Contains(e.Selection, RecordSelection{Key: "recent_plays", Status: "unsupported"}) {
				t.Fatal("snapshot used as a play")
			}
			if len(e.Sections) != 2 || e.Sections[0].Key != "best_new" || e.Sections[1].Key != "best_old" {
				t.Fatal("incorrect rating pools")
			}
			for i, section := range e.Sections {
				if len(section.Columns) != 8 || len(section.Rows) != 3 || section.Total == nil || *section.Total != 3 {
					t.Fatal("incomplete chart section")
				}
				for j, row := range section.Rows {
					id := 6 - i - 2*j
					data, _ := json.Marshal(row)
					if string(data) != fmt.Sprintf(`["Sample %d","DX MASTER 14+ (14.7)",100.5,%d,"✓",3456,3500,"SSS+ · FC · FS+"]`, id, 300+id) {
						t.Fatalf("unexpected order, unit or chart: %s", data)
					}
				}
			}
		})
	}
}

func TestMaishiftAdapterVisibilityAndIdentity(t *testing.T) {
	for _, tc := range []struct {
		name     string
		step     int
		from, to string
		status   int
		fail     bool
	}{
		{"wrong-account", 0, maiSubject, "someone-else", 0, true},
		{"unknown-region", 0, "intl", "na", 0, true},
		{"no-profile", 0, "profile", "absent", 0, true},
		{"missing-player-id", 0, "playerId", "otherId", 0, true},
		{"wrong-private-records-handle", 1, "가상", "wrong", 0, true},
		{"wrong-private-records-region", 1, "intl", "jp", 0, true},
		{"wrong-private-records-account", 1, `"version":13`, `"version":13,"playerId":"other"`, 0, true},
		{"stale-private-records", 1, "2025", "2024", 0, true},
		{"duplicate-chart-id", 1, `"chartId":2`, `"chartId":1`, 0, true},
		{"unknown-best-id", 1, "6,4,2", "9,4,2", 0, true},
		{"duplicate-best-id", 1, "6,4,2", "6,4,5", 0, true},
		{"null-best-id", 1, "6,4,2", "6,null,2", 0, true},
		{"null-score", 1, "3456", "null", 0, true},
		{"missing-score", 1, "dxScoreMax", "unspecified", 0, true},
		{"invalid-achievement", 1, "1005000", "1010001", 0, true},
		{"score-past-maximum", 1, "3456", "3501", 0, true},
		{"unsafe-rating", 0, "15342", "9007199254740992", 0, true},
		{"quoted-rating", 0, "15342", `"15342"`, 0, true},
		{"partial-play-count", 0, `,"current":89`, "", 0, true},
		{"null-current", 0, `"current":89`, `"current":null`, 0, true},
		{"impossible-play-count", 0, `"current":89`, `"current":503`, 0, true},
		{"invalid-class", 0, "SSS2", "private-class", 0, true},
		{"invalid-course", 0, "SHIN_DAN_10", "private-course", 0, true},
		{"invalid-combo", 1, "FULL_COMBO", "private-combo", 0, true},
		{"invalid-sync", 1, "FULL_SYNC_PLUS", "private-sync", 0, true},
		{"null-accuracy", 1, "true", "null", 0, true},
		{"missing-accuracy", 1, "ratingAccurate", "missing", 0, true},
		{"quoted-accuracy", 1, "true", `"true"`, 0, true},
		{"missing-constant", 1, "internalLevel", "missing", 0, true},
		{"private-profile", 2, "", "", 403, false},
		{"missing-public-profile", 2, "", "", 404, false},
		{"public-profile-timeout", 2, "", "", 503, false},
		{"public-profile-redirect", 2, "", "", 302, false},
		{"public-profile-handle", 2, "가상", "other", 0, false},
		{"public-profile-name", 2, "in-game-name", "other", 0, false},
		{"public-profile-region", 2, "intl", "na", 0, false},
		{"public-profile-rating", 2, "15342", "15343", 0, false},
		{"public-profile-class", 2, "SSS2", "B1", 0, false},
		{"public-profile-course", 2, "SHIN_DAN_10", "NONE", 0, false},
		{"public-profile-stars", 2, `"stars":9`, `"stars":0`, 0, false},
		{"public-profile-counts", 2, `{"total":502,"current":89}`, "null", 0, false},
		{"public-profile-sync", 2, "2025", "2024", 0, false},
		{"private-scores", 3, "", "", 403, false},
		{"public-scores-missing", 3, "", "", 404, false},
		{"public-scores-sync", 3, "2025", "2024", 0, false},
		{"public-scores-region", 3, "intl", "jp", 0, false},
		{"public-scores-handle", 3, "가상", "other", 0, false},
		{"public-scores-version", 3, `"version":13`, `"version":12`, 0, false},
		{"public-title", 3, "Sample 6", "another song", 0, false},
		{"public-omitted-score", 3, "dxScore", "hidden", 0, false},
		{"public-wrong-score", 3, "3456", "3467", 0, false},
		{"public-wrong-best", 3, "6,4,2", "7,4,2", 0, false},
		{"public-wrong-constant", 3, "147", "148", 0, false},
		{"public-wrong-accuracy", 3, "true", "false", 0, false},
		{"public-wrong-combo", 3, "FULL_COMBO", "ALL_PERFECT", 0, false},
		{"public-wrong-sync", 3, "FULL_SYNC_PLUS", "FULL_SYNC", 0, false},
		{"public-non-best-difference", 3, "Sample 7", "Unrelated", 0, false},
		{"changed-subject-on-recheck", 4, maiSubject, "changed", 0, true},
		{"changed-handle-on-recheck", 4, "가상", "changed", 0, false},
		{"changed-snapshot-on-recheck", 4, "2025", "2024", 0, false},
		{"changed-count-on-recheck", 4, "502", "503", 0, false},
		{"unreachable-recheck", 4, "", "", 503, true},
		{"provider-redirect", 0, "", "", 302, true},
		{"transport-errors-sanitized", 0, "", "", -1, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			replies := maiReplies("intl")[:tc.step+1]
			r := &replies[tc.step]
			r.status = tc.status
			if tc.from != "" {
				if !strings.Contains(r.body, tc.from) {
					t.Fatal("missing fixture key")
				}
				r.body = strings.Replace(r.body, tc.from, tc.to, 1)
			}
			e, err := maiRun(t, "intl", replies)
			if tc.fail {
				if err == nil || e.Visibility != "" {
					t.Fatal("accepted invalid response")
				}
			} else if err != nil || e.Visibility != "private" || len(e.Sections) != 2 {
				t.Fatal("did not retain only the validated private preview", err)
			}
		})
	}
}

func TestMaishiftAdapterAnonymousOwnerPreview(t *testing.T) {
	for _, handle := range []string{"null", `".."`, `"other/records"`, `"%2e"`} {
		replies := maiReplies("jp")[:2]
		for i := range replies {
			replies[i].body = strings.Replace(replies[i].body, `"가상"`, handle, 1)
		}
		e, err := maiRun(t, "jp", replies)
		if err != nil || e.Visibility != "private" {
			t.Fatal("unsafe public identity probe", err)
		}
	}
}

func TestMaishiftAdapterRateAndAuthorization(t *testing.T) {
	for i := 0; i < 5; i++ {
		for _, code := range []int{401, 429} {
			replies := maiReplies("na")[:i+1]
			replies[i].status = code
			replies[i].retry = "87"
			replies[i].body = maiAPIKey + maiToken
			e, err := maiRun(t, "na", replies)
			if e.Visibility != "" {
				t.Fatal("returned stale data")
			}
			var limited *maishiftRateLimitError
			if code == 401 && !errors.Is(err, errMaishiftUnauthorized) || code == 429 && (!errors.As(err, &limited) || limited.RetryAfter != 87*time.Second) {
				t.Fatalf("unexpected handling of status %d at step %d", code, i)
			}
		}
	}
	date := time.Now().UTC().Add(2 * time.Minute).Format(http.TimeFormat)
	if wait := maishiftRetryAfter(date); wait < 115*time.Second || wait > 2*time.Minute {
		t.Fatal("ignored Retry-After date")
	}
	if maishiftRetryAfter("malformed") <= 0 {
		t.Fatal("missing default retry delay")
	}
}

func TestMaishiftAdapterLimits(t *testing.T) {
	for i, limit := range []int{64 << 10, 8 << 20} {
		replies := maiReplies("jp")[:i+1]
		replies[i].body += strings.Repeat(" ", limit)
		if _, err := maiRun(t, "jp", replies); err == nil {
			t.Fatal("truncated response accepted")
		}
	}
	client := &http.Client{Transport: maiTransport(func(*http.Request) (*http.Response, error) { t.Fatal("unexpected request"); return nil, nil })}
	for _, args := range [][4]string{
		{maiAPIKey, maiToken, "", "intl"}, {maiAPIKey, maiToken, strings.Repeat("A", 257), "intl"},
		{maiAPIKey, maiToken, maiSubject, "us"}, {maiAPIKey, maiToken, maiSubject, "jp?region=na"},
		{maiAPIKey + "\n", maiToken, maiSubject, "jp"}, {"", maiToken, maiSubject, "jp"}, {maiAPIKey, "", maiSubject, "jp"},
	} {
		if _, err := fetchMaishift(context.Background(), client, args[0], args[1], args[2], args[3]); err == nil {
			t.Fatal("invalid input was accepted")
		}
	}
}

// Exercise the same comparison and serialization path for both projections.
func maiRecordFixtures(t *testing.T, edit func(map[string]any)) []maiReply {
	t.Helper()
	replies := maiReplies("intl")
	var snapshot map[string]any
	if err := json.Unmarshal([]byte(replies[1].body), &snapshot); err != nil {
		t.Fatal(err)
	}
	edit(snapshot)
	b, err := json.Marshal(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	replies[1].body, replies[3].body = string(b), string(b)
	return replies
}

func maiFieldValues(e RecordEnvelope) map[string]string {
	out := map[string]string{}
	for _, f := range e.Fields {
		out[f.Key] = fmt.Sprint(f.Value)
	}
	return out
}

func TestMaishiftBest50(t *testing.T) {
	for _, tc := range []struct {
		newCount, oldCount int
		fail               bool
	}{
		{15, 35, false}, {0, 35, false}, {15, 0, false}, {0, 0, false}, {16, 35, true}, {15, 36, true},
	} {
		t.Run(fmt.Sprintf("%d-new-%d-old", tc.newCount, tc.oldCount), func(t *testing.T) {
			replies := maiRecordFixtures(t, func(snapshot map[string]any) {
				example := snapshot["records"].([]any)[0].(map[string]any)
				records := []any{}
				ids := []int{}
				n := tc.newCount + tc.oldCount
				for id := 1; id <= n; id++ {
					chart := maps.Clone(example)
					chart["chartId"], chart["title"] = id, fmt.Sprintf("Song %d", id)
					chart["rating"] = 305 // Ties must preserve the provider's order.
					records = append(records, chart)
					ids = append(ids, n+1-id)
				}
				snapshot["records"] = records
				snapshot["best"] = map[string]any{"new": ids[:tc.newCount], "old": ids[tc.newCount:]}
			})
			if tc.fail {
				replies = replies[:2]
			}
			e, err := maiRun(t, "intl", replies)
			if tc.fail {
				if err == nil || e.Visibility != "" {
					t.Fatal("accepted oversized rating pool")
				}
				return
			}
			if err != nil || e.Visibility != "public" || len(e.Fields) != 24 {
				t.Fatalf("valid snapshot rejected: %v", err)
			}
			expectedID := tc.newCount + tc.oldCount
			s := 0
			for i, n := range []int{tc.newCount, tc.oldCount} {
				key := []string{"best_new", "best_old"}[i]
				if n == 0 {
					if !slices.Contains(e.Selection, RecordSelection{Key: "sections." + key, Status: "no_data"}) {
						t.Fatal("missing omission reason for empty pool")
					}
					continue
				}
				if s >= len(e.Sections) || e.Sections[s].Key != key || len(e.Sections[s].Rows) != n {
					t.Fatal("truncated or merged pool")
				}
				for _, row := range e.Sections[s].Rows {
					if row[0] != fmt.Sprintf("Song %d", expectedID) {
						t.Fatal("reordered or duplicated entry")
					}
					expectedID--
				}
				s++
			}
			if expectedID != 0 || len(e.Sections) != s || maiFieldValues(e)["played_charts"] != fmt.Sprint(tc.newCount+tc.oldCount) {
				t.Fatal("wrong count or extra highlights")
			}
		})
	}
}

func TestMaishiftChartTotalsAndPrecision(t *testing.T) {
	replies := maiRecordFixtures(t, func(snapshot map[string]any) {
		points := []int{939999, 940000, 979999, 995000, 1000000, 1004999, 1010000}
		combo := []string{"PLAYED", "PLAYED", "FULL_COMBO", "FULL_COMBO_PLUS", "FULL_COMBO_PLUS", "ALL_PERFECT", "ALL_PERFECT_PLUS"}
		sync := []string{"PLAYED", "SYNC_PLAY", "PLAYED", "FULL_SYNC", "FULL_SYNC_PLUS", "FULL_SYNC_DX", "FULL_SYNC_DX_PLUS"}
		for i, item := range snapshot["records"].([]any) {
			c := item.(map[string]any)
			c["achievement"], c["combo"], c["sync"] = points[i], combo[i], sync[i]
			c["ratingAccurate"] = i < 5
			c["type"], c["difficulty"], c["level"], c["internalLevel"] = "STANDARD", "RE_MASTER", "13+", 138
		}
	})
	e, err := maiRun(t, "intl", replies)
	if err != nil || e.Visibility != "public" {
		t.Fatal("invalid test record", err)
	}
	want := map[string]string{
		"region": "intl", "rating": "15342", "played_charts": "7", "best_estimated": "1",
		"play_count_total": "502", "play_count_current": "89", "class_rank": "SSS2", "course_rank": "SHIN DAN 10", "stars": "9",
		"aaa_or_better": "6", "s_or_better": "5", "s_plus_or_better": "4", "ss_or_better": "4", "ss_plus_or_better": "4", "sss_or_better": "3", "sss_plus": "1",
		"fc_or_better": "5", "fc_plus_or_better": "4", "ap_or_better": "2", "ap_plus": "1",
		"fs_or_better": "4", "fs_plus_or_better": "3", "fsd_or_better": "2", "fsd_plus": "1",
	}
	if got := maiFieldValues(e); !maps.Equal(got, want) {
		t.Fatalf("chart totals or profile wrong: %v", got)
	}
	data, _ := json.Marshal(e.Sections[0].Rows[0])
	if string(data) != `["Sample 6","STANDARD Re:MASTER 13+ (13.8)",100.4999,306,"≈",3456,3500,"SSS · AP · FDX"]` {
		t.Fatalf("incorrect accuracy, grade or precision: %s", data)
	}
	if e.Sections[0].Rows[2][7] != "AAA · SYNC PLAY" || e.Sections[1].Rows[2][7] != nil {
		t.Fatal("invented a grade or counted SYNC PLAY as FS")
	}
}

func TestMaishiftPlayCounts(t *testing.T) {
	for _, count := range []string{"null", `{"total":0,"current":0}`} {
		replies := maiReplies("jp")
		for _, i := range []int{0, 2, 4} {
			replies[i].body = strings.Replace(replies[i].body, `{"total":502,"current":89}`, count, 1)
			replies[i].body = strings.Replace(replies[i].body, `"SHIN_DAN_10"`, "null", 1)
		}
		e, err := maiRun(t, "jp", replies)
		if err != nil || e.Visibility != "public" {
			t.Fatal("nullable profile rejected", err)
		}
		f := maiFieldValues(e)
		if _, ok := f["course_rank"]; ok {
			t.Fatal("invented a dan rank")
		}
		for _, key := range []string{"play_count_total", "play_count_current"} {
			if count == "null" {
				if _, ok := f[key]; ok || !slices.Contains(e.Selection, RecordSelection{Key: "fields." + key, Status: "no_data"}) {
					t.Fatal("unknown play count was not omitted")
				}
			} else if f[key] != "0" {
				t.Fatal("real zero dropped")
			}
		}
	}
}

func TestMaishiftEmptyTitleRetainsChartButRequiresKey(t *testing.T) {
	original := `[{"chartId":123,"title":"","type":"DX","difficulty":"MASTER","level":"14+","internalLevel":148,"achievement":1007840,"combo":"FULL_COMBO_PLUS","sync":"FULL_SYNC_DX","dxScore":2494,"dxScoreMax":2781,"rating":333,"ratingAccurate":true}]`
	var rows maishiftCharts
	if err := json.Unmarshal([]byte(original), &rows); err != nil || rows[123].Title != "#123" || rows[123].Achievement.n != 1007840 {
		t.Fatal("empty title lost a real chart", err)
	}
	for _, replace := range []string{"", `"title":null,`, `"title":"\u0001",`} {
		if json.Unmarshal([]byte(strings.Replace(original, `"title":"",`, replace, 1)), &rows) == nil {
			t.Fatal("accepted malformed title")
		}
	}
}
func TestIntlJacketAllowlist(t *testing.T) {
	const u = "https://maimaidx-eng.com/maimai-mobile/img/Music/0ab4ef90123B_abc.png"
	if !maiJacketURL.MatchString(u) {
		t.Error("missing international jackets")
	}
	for _, invalid := range []string{u + "?abc", u + "#hash", strings.Replace(u, ".com/", ".com.example/", 1), strings.Replace(u, "/Music/", "/Music/../", 1), strings.Replace(u, "https", "http", 1)} {
		if maiJacketURL.MatchString(invalid) {
			t.Error("untrusted artwork")
		}
	}
}
