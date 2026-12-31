package community_test

import (
	"testing"
	"time"

	"github.com/pocketbase/dbx"

	"github.com/ericbaek/musecat-backend-core/handlers/community"
)

type pullWorker struct {
	fakeTranslator
	next func() (community.SourceContent, func(community.TranslationResult, error) error, error)
}

func (p *pullWorker) BindMaskedTranslationQueue(next func() (community.SourceContent, func(community.TranslationResult, error) error, error)) {
	p.next = next
}

func TestPullExpiresLastClaimWithoutDispatchingAgain(t *testing.T) {
	t.Setenv("MUSECAT_COMMUNITY_TRANSLATIONS_ENABLED", "true")
	app := newCommunityTestApp(t)
	defer app.Cleanup()
	token, _ := createCommunityUser(t, app)
	id := socialPost(t, app, token)
	r, err := app.FindRecordById(community.CollectionPost, id)
	if err != nil {
		t.Fatal(err)
	}
	r.Set("translation_status", "processing")
	r.Set("translation_attempts", 5)
	r.Set("translation_started_at", time.Now().UTC().Add(-11*time.Minute))
	r.Set("translate_after", time.Now().UTC().Add(-12*time.Minute))
	if err = app.Save(r); err != nil {
		t.Fatal(err)
	}
	worker := &pullWorker{}
	community.RegisterTranslationCron(app, worker)
	for range 2 {
		if _, finish, err := worker.next(); err != nil || finish != nil {
			t.Fatal("sixth attempt dispatched", err)
		}
	}
	r, err = app.FindRecordById(community.CollectionPost, id)
	if err != nil {
		t.Fatal(err)
	}
	if r.GetString("translation_status") != "failed" || r.GetInt("translation_attempts") != 5 || !r.GetDateTime("translation_started_at").IsZero() {
		t.Fatal("terminal lease was left in the pull queue")
	}
}

func TestPullIncludesBacklogAndPreservesOriginal(t *testing.T) {
	t.Setenv("MUSECAT_COMMUNITY_TRANSLATIONS_ENABLED", "true")
	t.Setenv("MUSECAT_COMMUNITY_TRANSLATIONS_PUBLIC", "false")
	app := newCommunityTestApp(t)
	defer app.Cleanup()
	token, _ := createCommunityUser(t, app)
	post := socialPost(t, app, token)
	comment := socialCreate(t, app, token, post, "", "", "응원합니다 @player 010-1234-5678")["id"].(string)
	p := &pullWorker{}
	community.RegisterTranslationCron(app, p)
	if p.next == nil {
		t.Fatal("missing pull callback")
	}
	if _, finish, err := p.next(); err != nil || finish != nil {
		t.Fatal("edit window bypassed", err)
	}
	for name, id := range map[string]string{community.CollectionPost: post, community.CollectionComment: comment} {
		record, err := app.FindRecordById(name, id)
		if err != nil {
			t.Fatal(err)
		}
		record.Set("translate_after", time.Now().UTC().Add(-24*time.Hour))
		if err := app.Save(record); err != nil {
			t.Fatal(err)
		}
	}
	translations := map[string]string{"게시글": "Post", "응원합니다 [[MCB0]] [[MCB1]]": "Good luck! [[MCB0]] [[MCB1]]"}
	for range 2 {
		source, finish, err := p.next()
		if err != nil || finish == nil || translations[source.Body] == "" {
			t.Fatal("missing work", source, err)
		}
		if err = finish(func() community.TranslationResult {
			out := community.TranslationResult{}
			for _, l := range community.TranslationTargets(community.SourceLocale(source)) {
				out[l] = community.LocalizedContent{Body: translations[source.Body]}
			}
			return out
		}(), nil); err != nil {
			t.Fatal(err)
		}
	}
	if _, finish, err := p.next(); err != nil || finish != nil {
		t.Fatal("repeated job", err)
	}
	for path, expected := range map[string]string{"/community/post?id=" + post: "Post", "/community/comment?id=" + comment: "Good luck! @player 010-1234-5678"} {
		for _, public := range []string{"false", "true"} {
			t.Setenv("MUSECAT_COMMUNITY_TRANSLATIONS_PUBLIC", public)
			data := decodeBody(t, communityRequest(t, app, "GET", path+"&locale=en-US", "", ""))
			if data["translated"] != (public == "true") || (public == "true" && data["body"] != expected) {
				t.Fatal(data)
			}
			original := decodeBody(t, communityRequest(t, app, "GET", path+"&locale=ko-KR", "", ""))
			if original["translated"] != false || original["body"] != map[string]string{"Post": "게시글", "Good luck! @player 010-1234-5678": "응원합니다 @player 010-1234-5678"}[expected] {
				t.Fatal(original)
			}
		}
	}
}

func TestPullTranslationWindowAndAllDirections(t *testing.T) {
	t.Setenv("MUSECAT_COMMUNITY_TRANSLATIONS_ENABLED", "true")
	t.Setenv("MUSECAT_COMMUNITY_TRANSLATIONS_PUBLIC", "true")
	t.Setenv("MUSECAT_TRANSLATION_KST_DATE", "2024-05-02")
	app := newCommunityTestApp(t)
	defer app.Cleanup()
	token, _ := createCommunityUser(t, app)
	post := socialPost(t, app, token)
	comment := socialCreate(t, app, token, post, "", "", "Good luck!")["id"].(string)
	reply := socialCreate(t, app, token, post, comment, "", "頑張って！")["id"].(string)
	day := time.Date(2024, 5, 1, 15, 0, 0, 0, time.UTC)
	before := socialPost(t, app, token)
	after := socialCreate(t, app, token, post, "", "", "Tomorrow")["id"].(string)
	for _, tc := range []struct {
		collection, id string
		when           time.Time
	}{
		{community.CollectionPost, post, day},
		{community.CollectionComment, comment, day.Add(time.Hour)},
		{community.CollectionComment, reply, day.Add(24*time.Hour - time.Millisecond)},
		{community.CollectionPost, before, day.Add(-time.Millisecond)},
		{community.CollectionComment, after, day.Add(24 * time.Hour)},
	} {
		_, err := app.DB().NewQuery("UPDATE " + tc.collection + " SET created={:ts}, translate_after={:ts} WHERE id={:id}").Bind(dbx.Params{"ts": tc.when.Format("2006-01-02 15:04:05.000Z"), "id": tc.id}).Execute()
		if err != nil {
			t.Fatal(err)
		}
	}
	p := &pullWorker{}
	community.RegisterTranslationCron(app, p)
	texts := map[string]string{"ko-KR": "게시글", "en-US": "Good luck!", "ja-JP": "頑張って！", "zh-CN": "加油", "zh-TW": "加油", "vi-VN": "Cố lên", "id-ID": "Semangat"}
	for range 3 {
		src, finish, err := p.next()
		if err != nil || finish == nil {
			t.Fatal(src, err)
		}
		lang := community.SourceLocale(src)
		if texts[lang] != src.Body {
			t.Fatal("unexpected claim", src)
		}
		out := community.TranslationResult{}
		for _, key := range community.TranslationTargets(lang) {
			out[key] = community.LocalizedContent{Body: texts[key]}
		}
		if err := finish(out, nil); err != nil {
			t.Fatal(err)
		}
	}
	if _, fn, err := p.next(); err != nil || fn != nil {
		t.Fatal("outside date", err)
	}
	for path, source := range map[string]string{"/community/post?id=" + post: "ko-KR", "/community/comment?id=" + comment: "en-US", "/community/comment?id=" + reply: "ja-JP"} {
		for target, body := range texts {
			res := decodeBody(t, communityRequest(t, app, "GET", path+"&locale="+target, "", ""))
			if res["locale"] != target || res["source_locale"] != source || res["body"] != body || res["translated"] != (source != target) {
				t.Fatal(res)
			}
		}
	}
	t.Setenv("MUSECAT_TRANSLATION_KST_DATE", "invalid")
	if _, fn, err := p.next(); err == nil || fn != nil {
		t.Fatal("bad date must not open queue")
	}
}

func TestPullRejectsBlankTranslation(t *testing.T) {
	app := newCommunityTestApp(t)
	defer app.Cleanup()
	token, _ := createCommunityUser(t, app)
	id := socialPost(t, app, token)
	r, err := app.FindRecordById(community.CollectionPost, id)
	if err != nil {
		t.Fatal(err)
	}
	r.Set("translate_after", time.Now().Add(-time.Hour))
	if err := app.Save(r); err != nil {
		t.Fatal(err)
	}
	p := &pullWorker{}
	community.RegisterTranslationCron(app, p)
	_, finish, err := p.next()
	if err != nil || finish == nil {
		t.Fatal(err)
	}
	if err := finish(community.TranslationResult{"en-US": {Body: "  "}, "ja-JP": {Body: "投稿"}}, nil); err != nil {
		t.Fatal(err)
	}
	r, err = app.FindRecordById(community.CollectionPost, id)
	if err != nil || r.GetString("translation_status") != "failed" {
		t.Fatal("blank result was not rejected", err)
	}
}

func TestLegacyTranslationsSurviveBackfill(t *testing.T) {
	t.Setenv("MUSECAT_COMMUNITY_TRANSLATIONS_ENABLED", "true")
	t.Setenv("MUSECAT_COMMUNITY_TRANSLATIONS_PUBLIC", "true")

	app := newCommunityTestApp(t)
	defer app.Cleanup()
	token, _ := createCommunityUser(t, app)
	id := socialPost(t, app, token)
	record, err := app.FindRecordById(community.CollectionPost, id)
	if err != nil {
		t.Fatal(err)
	}
	record.Set("translation_status", "ready")
	record.Set("translations", community.TranslationResult{"en-US": {Body: "old"}, "ja-JP": {Body: "旧"}})
	record.Set("translate_after", time.Now().Add(-time.Hour))
	if err = app.Save(record); err != nil {
		t.Fatal(err)
	}
	p := &pullWorker{}
	community.RegisterTranslationCron(app, p)
	if _, finish, err := p.next(); err != nil || finish != nil {
		t.Fatal("unexpected backfill", err)
	}
	// Simulate the Full forward migration without importing it into Core.
	record.Set("translation_status", "pending")
	record.Set("translation_attempts", 0)
	if err = app.Save(record); err != nil {
		t.Fatal(err)
	}
	if read := decodeBody(t, communityRequest(t, app, "GET", "/community/post?id="+id+"&locale=en-US", "", "")); read["body"] != "old" {
		t.Fatal("queued translation disappeared")
	}
	source, finish, err := p.next()
	if err != nil || finish == nil {
		t.Fatal("missing backfill", err)
	}
	read := func(locale string) any {
		return decodeBody(t, communityRequest(t, app, "GET", "/community/post?id="+id+"&locale="+locale, "", ""))["body"]
	}
	if read("en-US") != "old" {
		t.Fatal("lost previous translation")
	}
	result := community.TranslationResult{}
	for _, key := range community.TranslationTargets(community.SourceLocale(source)) {
		result[key] = community.LocalizedContent{Body: "new " + key}
	}
	if err = finish(result, nil); err != nil {
		t.Fatal(err)
	}
	if read("vi-VN") != "new vi-VN" {
		t.Fatal("new locale missing")
	}
	if _, again, err := p.next(); err != nil || again != nil {
		t.Fatal("repeated backfill", err)
	}
}
