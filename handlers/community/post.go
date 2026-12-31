package community

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/ericbaek/musecat-backend-core/service/communitylikes"
	"github.com/ericbaek/musecat-backend-core/service/communitymention"
	"github.com/ericbaek/musecat-backend-core/service/usernotification"
	"github.com/ericbaek/musecat-backend-core/service/xp"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/apis"
	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tools/filesystem"
	"github.com/pocketbase/pocketbase/tools/hook"
	"github.com/pocketbase/pocketbase/tools/router"
	"github.com/pocketbase/pocketbase/tools/types"

	userhandler "github.com/ericbaek/musecat-backend-core/handlers/user"
)

const (
	CollectionPost      = "community_post"
	OriginalLocale      = "ko-KR"
	translationDelay    = 5 * time.Minute
	defaultPostPageSize = 30
	maxPostPageSize     = 100
	MaxPostPhotos       = 8
	MaxPostPhotoBytes   = 10 << 20
	MaxPostBodyBytes    = MaxPostPhotos*MaxPostPhotoBytes + (1 << 20)
)

var allowedFlairs = map[string]struct{}{
	"achievement": {},
	"question":    {},
	"tip":         {},
	"news":        {},
	"event":       {},
	"art":         {},
	"chitchat":    {},
}

type postInput struct {
	BodyDocument json.RawMessage `json:"body_document"`
	document     communitymention.Node
	Mentions     []communitymention.Mention `json:"mentions"`
	Title        string                     `json:"title"`
	Body         string                     `json:"body"`
	Flair        string                     `json:"flair"`
	GameSeries   string                     `json:"game_series"`
	Photos       []*filesystem.File         `json:"-"`
	PhotoOrder   []postPhotoReference       `json:"photo_order,omitempty"`
}

// A reference selects exactly one retained filename or zero-based upload index.
type postPhotoReference struct {
	Name   string `json:"name,omitempty"`
	Upload *int   `json:"upload,omitempty"`
}

func finalPostPhotos(existing []string, input postInput) ([]any, error) {
	result := make([]any, 0, MaxPostPhotos)
	if input.PhotoOrder == nil {
		for _, name := range existing {
			result = append(result, name)
		}
		for _, file := range input.Photos {
			result = append(result, file)
		}
	} else {
		retained := map[string]bool{}
		for _, name := range existing {
			retained[name] = true
		}
		usedNames, usedUploads := map[string]bool{}, map[int]bool{}
		for _, ref := range input.PhotoOrder {
			if (ref.Name != "") == (ref.Upload != nil) {
				return nil, fmt.Errorf("invalid_photo_order")
			}
			if ref.Upload != nil {
				index := *ref.Upload
				if index < 0 || index >= len(input.Photos) || usedUploads[index] {
					return nil, fmt.Errorf("invalid_photo_order")
				}
				usedUploads[index] = true
				result = append(result, input.Photos[index])
			} else {
				if !retained[ref.Name] || usedNames[ref.Name] {
					return nil, fmt.Errorf("invalid_photo_order")
				}
				usedNames[ref.Name] = true
				result = append(result, ref.Name)
			}
		}
		if len(usedUploads) != len(input.Photos) {
			return nil, fmt.Errorf("invalid_photo_order")
		}
	}
	if len(result) > MaxPostPhotos {
		return nil, fmt.Errorf("too_many_photos")
	}
	if input.Flair == "achievement" && len(result) == 0 {
		return nil, fmt.Errorf("achievement_photo_required")
	}
	return result, nil
}

func RegisterRoutes(se *core.ServeEvent) { RegisterAccountRoutes(se.Router.RouterGroup) }

// RegisterAccountRoutes shares the same guards and body limits on both transports.
// RegisterAccountRoutes binds firstPartyAuth only when the caller selects
// configured first-party Native sessions; delegated registration passes none.
func RegisterAccountRoutes(api *router.RouterGroup[*core.RequestEvent], firstPartyAuth ...*hook.Handler[*core.RequestEvent]) {
	api.GET("/community/posts", ListPosts).Bind(firstPartyAuth...)
	api.GET("/community/post", GetPost).Bind(firstPartyAuth...)
	api.GET("/community/comments", ListComments).Bind(firstPartyAuth...)
	api.GET("/community/comment", GetComment).Bind(firstPartyAuth...)
	auth := api.Group("/community").Bind(firstPartyAuth...).Bind(
		apis.RequireAuth("user"),
		userhandler.RequireActiveUser(),
	)
	auth.PUT("/post/view", ViewPost).Bind(apis.BodyLimit(1024))
	auth.DELETE("/post/view", ViewPost).Bind(apis.BodyLimit(1024))
	auth.POST("/post", CreatePost).Bind(apis.BodyLimit(MaxPostBodyBytes))
	auth.PUT("/post", UpdatePost).Bind(apis.BodyLimit(MaxPostBodyBytes))
	auth.DELETE("/post", DeletePost)
	auth.POST("/comment", CreateComment).Bind(apis.BodyLimit(MaxCommentBodyBytes))
	auth.PUT("/comment", UpdateComment).Bind(apis.BodyLimit(MaxCommentBodyBytes))
	auth.DELETE("/comment", DeleteComment)
	auth.GET("/post/likes", ListPostLikes)
	auth.PUT("/post/like", LikePost)
	auth.DELETE("/post/like", LikePost)
	auth.PUT("/comment/like", LikeComment)
	auth.DELETE("/comment/like", LikeComment)
}

func CreatePost(re *core.RequestEvent) error {
	defer func() {
		if re.Request.MultipartForm != nil {
			re.Request.MultipartForm.RemoveAll()
		}
	}()
	input, err := decodePostInput(re)
	if err != nil {
		return re.JSON(http.StatusBadRequest, map[string]any{"error": "invalid JSON body", "details": err.Error()})
	}
	if err := validatePostInput(re.App, &input); err != nil {
		return re.JSON(http.StatusBadRequest, map[string]any{"error": "validation failed", "details": err.Error()})
	}

	if input.Flair == "achievement" && len(input.Photos) == 0 {
		return re.JSON(http.StatusBadRequest, map[string]any{"error": "achievement posts require at least one photo"})
	}

	collection, err := re.App.FindCollectionByNameOrId(CollectionPost)
	if err != nil {
		return re.JSON(http.StatusBadGateway, map[string]any{"error": "failed to load community post schema", "details": err.Error()})
	}

	now := time.Now().UTC()
	editableUntil := now.Add(translationDelay)
	record := core.NewRecord(collection)
	record.Set("author", re.Auth.Id)
	record.Set("game_series", input.GameSeries)
	record.Set("title", input.Title)
	record.Set("mentions", input.Mentions)
	record.Set("arcades", communitymention.ArcadeIDs(input.Mentions))
	record.Set("body_document", input.document)
	record.Set("original_locale", OriginalLocale)
	record.Set("flair", input.Flair)
	record.Set("status", "active")
	record.Set("editable_until", editableUntil)
	record.Set("translate_after", editableUntil)
	resetTranslation(record, SourceContent{Title: input.Title, Body: input.Body}, now)
	record.Set("photos", input.Photos)
	var feedback *xp.ExpFeedback
	if err := re.App.RunInTransaction(func(tx core.App) error {
		if err := tx.Save(record); err != nil {
			return err
		}
		if record.GetString("flair") == "achievement" {
			var err error
			feedback, err = xp.AwardCommunityWithFeedbackTx(tx, re.Auth.Id, "post", record.Id, now)
			if err != nil {
				return err
			}
		}
		return usernotification.NotifyMentionsTx(tx, record, re.Auth.Id)
	}); err != nil {
		return re.JSON(http.StatusBadGateway, map[string]any{"error": "failed to create community post", "details": err.Error()})
	}
	return servePost(re, record, OriginalLocale, http.StatusCreated, feedback)
}

func UpdatePost(re *core.RequestEvent) error {
	defer func() {
		if re.Request.MultipartForm != nil {
			re.Request.MultipartForm.RemoveAll()
		}
	}()
	id := strings.TrimSpace(re.Request.URL.Query().Get("id"))
	if id == "" {
		return re.JSON(http.StatusBadRequest, map[string]any{"error": "id is required"})
	}
	input, err := decodePostInput(re)
	if err != nil {
		return re.JSON(http.StatusBadRequest, map[string]any{"error": "invalid JSON body", "details": err.Error()})
	}
	if err := validatePostInput(re.App, &input); err != nil {
		return re.JSON(http.StatusBadRequest, map[string]any{"error": "validation failed", "details": err.Error()})
	}

	now := time.Now().UTC()
	var updated *core.Record
	err = re.App.RunInTransaction(func(tx core.App) error {
		record, err := tx.FindRecordById(CollectionPost, id)
		if err != nil || record.GetString("status") != "active" {
			return fmt.Errorf("not_found")
		}
		if record.GetString("author") != re.Auth.Id {
			return fmt.Errorf("forbidden")
		}
		if !now.Before(record.GetDateTime("editable_until").Time().UTC()) {
			return fmt.Errorf("edit_window_closed")
		}

		photos, err := finalPostPhotos(record.GetStringSlice("photos"), input)
		if err != nil {
			return err
		}
		document := any(input.document)
		beforeMentions, _ := json.Marshal(communitymention.Read(record))
		nextMentions := input.Mentions
		if nextMentions == nil {
			nextMentions = []communitymention.Mention{}
		}
		afterMentions, _ := json.Marshal(nextMentions)
		if len(input.BodyDocument) == 0 && communitymention.Body(record) == input.Body && string(beforeMentions) == string(afterMentions) {
			document = postDocument(record)
		}
		record.Set("body_document", document)
		record.Set("game_series", input.GameSeries)
		record.Set("title", input.Title)
		record.Set("mentions", input.Mentions)
		record.Set("arcades", communitymention.ArcadeIDs(input.Mentions))
		record.Set("flair", input.Flair)
		record.Set("photos", photos)

		resetTranslation(record, SourceContent{Title: input.Title, Body: input.Body}, now)
		if err := tx.Save(record); err != nil {
			return err
		}
		if err := usernotification.NotifyMentionsTx(tx, record, re.Auth.Id); err != nil {
			return err
		}
		updated = record
		return nil
	})
	if err != nil {
		switch err.Error() {
		case "not_found":
			return re.JSON(http.StatusNotFound, map[string]any{"error": "community post not found"})
		case "forbidden":
			return re.JSON(http.StatusForbidden, map[string]any{"error": "only the author can edit this post"})
		case "invalid_photo_order":
			return re.JSON(http.StatusBadRequest, map[string]any{"error": "invalid photo_order"})
		case "achievement_photo_required":
			return re.JSON(http.StatusBadRequest, map[string]any{"error": "achievement posts require at least one photo"})
		case "too_many_photos":
			return re.JSON(http.StatusBadRequest, map[string]any{"error": "photos must have at most 8 items"})
		case "edit_window_closed":
			return re.JSON(http.StatusConflict, map[string]any{"error": "the five-minute edit window has closed"})
		default:
			return re.JSON(http.StatusBadGateway, map[string]any{"error": "failed to update community post", "details": err.Error()})
		}
	}
	return servePost(re, updated, OriginalLocale, http.StatusOK)
}

// DeletePost hides the post from all public reads and drops its public files.
// The tombstone is retained so retries by its author are idempotent.
func DeletePost(re *core.RequestEvent) error {
	id := strings.TrimSpace(re.Request.URL.Query().Get("id"))
	if id == "" {
		return re.JSON(http.StatusBadRequest, map[string]any{"error": "id is required"})
	}
	err := re.App.RunInTransaction(func(tx core.App) error {
		record, err := tx.FindRecordById(CollectionPost, id)
		if err != nil {
			return fmt.Errorf("not_found")
		}
		if record.GetString("author") != re.Auth.Id {
			return fmt.Errorf("forbidden")
		}
		if record.GetString("status") == "deleted" {
			return nil
		}
		if err := xp.RevokeCommunityTx(tx, record.GetString("author"), "post", record.Id); err != nil {
			return err
		}
		if err := revokeLikesXP(tx, "community_post_like", "post", record.Id); err != nil {
			return err
		}
		record.Set("status", "deleted")
		record.Set("photos", []string{})
		record.Set("translations", map[string]any{})
		record.Set("translation_started_at", "")
		record.Set("translation_error", "")
		if err := tx.Save(record); err != nil {
			return err
		}
		comments, err := tx.FindAllRecords(CollectionComment, dbx.HashExp{"post": id})
		if err != nil {
			return err
		}
		for _, comment := range comments {
			if err = eraseComment(tx, comment); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		switch err.Error() {
		case "not_found":
			return re.JSON(http.StatusNotFound, map[string]any{"error": "community post not found"})
		case "forbidden":
			return re.JSON(http.StatusForbidden, map[string]any{"error": "only the author can delete this post"})
		default:
			return re.JSON(http.StatusBadGateway, map[string]any{"error": "failed to delete community post"})
		}
	}
	return re.NoContent(http.StatusNoContent)
}

func GetPost(re *core.RequestEvent) error {
	id := strings.TrimSpace(re.Request.URL.Query().Get("id"))
	if id == "" {
		return re.JSON(http.StatusBadRequest, map[string]any{"error": "id is required"})
	}
	record, err := re.App.FindRecordById(CollectionPost, id)
	if err != nil || record.GetString("status") != "active" {
		return re.JSON(http.StatusNotFound, map[string]any{"error": "community post not found"})
	}
	locale, err := requestedLocale(re.Request.URL.Query().Get("locale"))
	if err != nil {
		return re.JSON(http.StatusBadRequest, map[string]any{"error": err.Error()})
	}
	return servePost(re, record, locale, http.StatusOK)
}

func ListPosts(re *core.RequestEvent) error {
	page, perPage, err := parsePagination(re.Request.URL.Query().Get("page"), re.Request.URL.Query().Get("per_page"))
	if err != nil {
		return re.JSON(http.StatusBadRequest, map[string]any{"error": err.Error()})
	}
	locale, err := requestedLocale(re.Request.URL.Query().Get("locale"))
	if err != nil {
		return re.JSON(http.StatusBadRequest, map[string]any{"error": err.Error()})
	}

	query := re.Request.URL.Query()
	sort := query.Get("sort")
	if sort != "" && sort != "newest" && sort != "popular" {
		return re.JSON(http.StatusBadRequest, map[string]any{"error": "invalid sort"})
	}
	author, flair := strings.TrimSpace(query.Get("author")), strings.TrimSpace(query.Get("flair"))
	hasImages := query.Get("has_images")
	if hasImages != "" && hasImages != "true" {
		return re.JSON(http.StatusBadRequest, map[string]any{"error": "has_images must be true"})
	}

	// Build the facet scope once. Only the selected game filter is left out of
	// the game picker. Both sort orders and the total use the identical scope.
	gameFacetFilter := dbx.And(dbx.HashExp{"status": "active"})
	var arcade struct {
		ID   string `db:"id" json:"id"`
		Name string `db:"name" json:"name"`
	}
	if values, ok := query["arcade"]; ok {
		privateSocialResponse(re)
		if len(values) != 1 || strings.TrimSpace(values[0]) == "" || (flair != "" && flair != "achievement") {
			return re.JSON(http.StatusBadRequest, map[string]any{"error": "expected one arcade and achievement flair"})
		}
		err = re.App.DB().NewQuery(`
			SELECT a.id, b.name FROM arcade a
			JOIN arcade_basic b ON b.id = a.basic AND b.arcade = a.id
			WHERE a.id = {:id} AND a.public = 1 AND a.closed = 0
		`).Bind(dbx.Params{"id": strings.TrimSpace(values[0])}).One(&arcade)
		if errors.Is(err, sql.ErrNoRows) {
			return re.JSON(http.StatusNotFound, map[string]any{"error": "arcade not found"})
		}
		if err != nil {
			return re.JSON(http.StatusBadGateway, map[string]any{"error": "failed to load arcade"})
		}
		flair, hasImages = "achievement", "true"
		gameFacetFilter = dbx.And(gameFacetFilter, dbx.NewExp(
			"EXISTS (SELECT 1 FROM json_each(community_post.arcades) linked WHERE linked.value = {:arcade})",
			dbx.Params{"arcade": arcade.ID},
		))
	}
	if author != "" {
		gameFacetFilter = dbx.And(gameFacetFilter, dbx.HashExp{"author": author})
	}
	if flair == "info" {
		gameFacetFilter = dbx.And(gameFacetFilter, dbx.In("flair", "tip", "news"))
	} else if flair != "" {
		if _, ok := allowedFlairs[flair]; !ok {
			return re.JSON(http.StatusBadRequest, map[string]any{"error": "flair is invalid"})
		}
		gameFacetFilter = dbx.And(gameFacetFilter, dbx.HashExp{"flair": flair})
	}
	if hasImages == "true" {
		gameFacetFilter = dbx.And(gameFacetFilter, dbx.NewExp("json_array_length(photos) > 0"))
	}

	countFilter := gameFacetFilter
	series := query["game_series"]
	if len(series) > 50 {
		return re.JSON(http.StatusBadRequest, map[string]any{"error": "at most 50 game series are allowed"})
	}
	if len(series) > 0 {
		ids := make([]any, 0, len(series))
		for _, id := range series {
			if id = strings.TrimSpace(id); id == "" {
				return re.JSON(http.StatusBadRequest, map[string]any{"error": "game_series must not be empty"})
			}
			ids = append(ids, id)
		}
		countFilter = dbx.And(countFilter, dbx.In("game_series", ids...))
	}

	total, err := re.App.CountRecords(CollectionPost, countFilter)
	if err != nil {
		return re.JSON(http.StatusBadGateway, map[string]any{"error": "failed to count community posts"})
	}
	order := []string{"created DESC", "id DESC"}
	if sort == "popular" {
		order = append([]string{"(SELECT COUNT(*) FROM community_post_like WHERE post = community_post.id) DESC"}, order...)
	}
	var records []*core.Record
	err = re.App.RecordQuery(CollectionPost).AndWhere(countFilter).OrderBy(order...).
		Limit(int64(perPage)).Offset(int64((page - 1) * perPage)).All(&records)
	if err != nil {
		return re.JSON(http.StatusBadGateway, map[string]any{"error": "failed to list community posts", "details": err.Error()})
	}
	items, err := postResponses(re.App, records, locale, viewerID(re))
	if err != nil {
		return err
	}
	var gameRows []struct {
		ID string `db:"game_series"`
	}
	if err := re.App.DB().Select("game_series").Distinct(true).From(CollectionPost).Where(gameFacetFilter).AndWhere(dbx.NewExp("game_series != ''")).OrderBy("game_series").All(&gameRows); err != nil {
		return re.JSON(http.StatusBadGateway, map[string]any{"error": "failed to list community games"})
	}
	gameIDs := make([]string, 0, len(gameRows))
	for _, row := range gameRows {
		gameIDs = append(gameIDs, row.ID)
	}

	privateSocialResponse(re)
	lastPage := 0
	if total > 0 {
		lastPage = int((total + int64(perPage) - 1) / int64(perPage))
	}
	response := map[string]any{
		"page": page, "per_page": perPage, "last_page": lastPage, "total": total, "items": items, "game_series_ids": gameIDs,
	}
	if arcade.ID != "" {
		response["arcade"] = arcade
	}
	// An author's achievement gallery also reports the likes that author has
	// received, independent of the current game filter and page.
	if author != "" && strings.TrimSpace(query.Get("flair")) == "achievement" {
		received, err := communitylikes.ReceivedAchievementLikeCount(re.App, author)
		if err != nil {
			return re.JSON(http.StatusBadGateway, map[string]any{"error": "failed to count received likes"})
		}
		response["author_received_like_count"] = received
	}
	return re.JSON(http.StatusOK, response)
}

func decodePostInput(re *core.RequestEvent) (postInput, error) {
	var input postInput
	if strings.HasPrefix(re.Request.Header.Get("Content-Type"), "multipart/form-data") {
		if err := re.Request.ParseMultipartForm(MaxPostBodyBytes); err != nil {
			return input, err
		}
		input.Title = re.Request.FormValue("title")
		input.Body = re.Request.FormValue("body")
		if values, ok := re.Request.MultipartForm.Value["body_document"]; ok {
			if len(values) != 1 {
				return input, fmt.Errorf("invalid body_document")
			}
			input.BodyDocument = json.RawMessage(values[0])
		}
		if values, ok := re.Request.MultipartForm.Value["mentions"]; ok {
			if len(values) != 1 || json.Unmarshal([]byte(values[0]), &input.Mentions) != nil {
				return input, fmt.Errorf("invalid mentions")
			}
		}
		input.Flair = re.Request.FormValue("flair")
		input.GameSeries = re.Request.FormValue("game_series")
		files, err := re.FindUploadedFiles("photos")
		if err != nil && !errors.Is(err, http.ErrMissingFile) {
			return input, err
		}
		input.Photos = files
		if values, exists := re.Request.MultipartForm.Value["photo_order"]; exists {
			if len(values) != 1 {
				return input, fmt.Errorf("invalid photo_order")
			}
			decoder := json.NewDecoder(strings.NewReader(values[0]))
			decoder.DisallowUnknownFields()
			if err := decoder.Decode(&input.PhotoOrder); err != nil || input.PhotoOrder == nil {
				return input, fmt.Errorf("invalid photo_order")
			}
		}
	} else if err := json.NewDecoder(io.LimitReader(re.Request.Body, 1<<20)).Decode(&input); err != nil {
		return input, err
	}
	if len(input.BodyDocument) > 0 {
		doc, body, mentions, err := communitymention.ParseDocument(input.BodyDocument)
		if err != nil {
			return input, err
		}
		input.document = doc
		input.Body = body
		input.Mentions = mentions
	}
	input.Title = strings.TrimSpace(input.Title)
	if len(input.Mentions) == 0 && len(input.BodyDocument) == 0 {
		input.Body = strings.TrimSpace(input.Body)
	}
	input.Flair = strings.ToLower(strings.TrimSpace(input.Flair))
	input.GameSeries = strings.TrimSpace(input.GameSeries)
	if input.Flair == "" {
		input.Flair = "chitchat"
	}
	return input, nil
}

func validatePostInput(app core.App, input *postInput) error {
	if err := communitymention.Validate(app, input.Body, input.Mentions); err != nil {
		return err
	}
	if len(input.BodyDocument) == 0 {
		input.document = communitymention.DocumentFromText(input.Body, input.Mentions)
		raw, _ := json.Marshal(input.document)
		if _, _, _, err := communitymention.ParseDocument(raw); err != nil {
			return err
		}
	}
	if err := validatePhotos(input.Photos, MaxPostPhotos); err != nil {
		return err
	}
	if strings.TrimSpace(input.Body) == "" && input.Flair != "achievement" {
		return fmt.Errorf("body is required")
	}
	if len([]rune(input.Body)) > 10000 {
		return fmt.Errorf("body must be at most 10000 characters")
	}
	if len([]rune(input.Title)) > 200 {
		return fmt.Errorf("title must be at most 200 characters")
	}
	if _, ok := allowedFlairs[input.Flair]; !ok {
		return fmt.Errorf("flair is invalid")
	}
	if input.Flair == "achievement" && input.GameSeries == "" {
		return fmt.Errorf("game_series is required for achievements")
	}
	if input.GameSeries != "" {
		if _, err := app.FindRecordById("game_series", input.GameSeries); err != nil {
			return fmt.Errorf("game_series not found")
		}
	}
	return nil
}

func buildPostResponse(app core.App, record *core.Record, requested string) map[string]any {
	authorName := record.GetString("author")
	title := record.GetString("title")
	body := communitymention.Body(record)
	document := communitymention.BodyDocument(record)
	mentions := communitymention.Read(record)
	source := SourceContent{Title: title, Body: body}
	source.locale = detectOriginal(source, mentions)
	value, sourceLocale, translated := servedContent(record, source, requested)
	servedLocale := sourceLocale
	if translated {
		if doc, links, valid := communitymention.TranslatedDocument(value.Body, mentions); valid {
			title, body, document, mentions, servedLocale = value.Title, value.Body, doc, links, requested
		} else {
			translated = false
		}
	}
	return map[string]any{
		"id":                 record.Id,
		"author":             record.GetString("author"),
		"author_name":        authorName,
		"game_series":        record.GetString("game_series"),
		"title":              title,
		"body":               body,
		"mentions":           mentions,
		"body_document":      document,
		"flair":              record.GetString("flair"),
		"photos":             append([]string{}, record.GetStringSlice("photos")...),
		"locale":             servedLocale,
		"requested_locale":   requested,
		"source_locale":      sourceLocale,
		"translated":         translated,
		"translation_status": record.GetString("translation_status"),
		"editable_until":     record.Get("editable_until"),
		"translated_at":      record.Get("translated_at"),
		"created":            record.Get("created"),
		"updated":            record.Get("updated"),
	}
}

func decodeTranslations(record *core.Record) TranslationResult {
	result := TranslationResult{}
	raw := record.GetRaw("translations")
	switch value := raw.(type) {
	case types.JSONRaw:
		_ = json.Unmarshal(value, &result)
	case json.RawMessage:
		_ = json.Unmarshal(value, &result)
	case []byte:
		_ = json.Unmarshal(value, &result)
	case string:
		_ = json.Unmarshal([]byte(value), &result)
	default:
		encoded, err := json.Marshal(value)
		if err == nil {
			_ = json.Unmarshal(encoded, &result)
		}
	}
	return result
}

func requestedLocale(raw string) (string, error) {
	locale := strings.TrimSpace(raw)
	if locale == "" {
		return OriginalLocale, nil
	}
	switch locale {
	case "ko-KR", "en-US", "ja-JP", "zh-CN", "zh-TW", "vi-VN", "id-ID":
		return locale, nil
	default:
		return "", fmt.Errorf("locale must be one of ko-KR, en-US, ja-JP, zh-CN, zh-TW, vi-VN, id-ID")
	}
}

// TranslationsEnabled reports whether the optional community translation runtime
// is explicitly enabled. It defaults off independently of provider credentials.
func TranslationsEnabled() bool {
	value := strings.ToLower(strings.TrimSpace(os.Getenv("MUSECAT_COMMUNITY_TRANSLATIONS_ENABLED")))
	return value == "1" || value == "true" || value == "yes"
}

func translationsPublic() bool {
	if !TranslationsEnabled() {
		return false
	}
	value := strings.ToLower(strings.TrimSpace(os.Getenv("MUSECAT_COMMUNITY_TRANSLATIONS_PUBLIC")))
	return value == "1" || value == "true" || value == "yes"
}

func parsePagination(rawPage, rawPerPage string) (int, int, error) {
	page := 1
	perPage := defaultPostPageSize
	if raw := strings.TrimSpace(rawPage); raw != "" {
		value, err := strconv.Atoi(raw)
		if err != nil || value < 1 {
			return 0, 0, fmt.Errorf("page must be a positive integer")
		}
		page = value
	}
	if raw := strings.TrimSpace(rawPerPage); raw != "" {
		value, err := strconv.Atoi(raw)
		if err != nil || value < 1 || value > maxPostPageSize {
			return 0, 0, fmt.Errorf("per_page must be between 1 and %d", maxPostPageSize)
		}
		perPage = value
	}
	return page, perPage, nil
}

func contentHash(title, body string) string {
	sum := sha256.Sum256([]byte(title + "\x00" + body))
	return hex.EncodeToString(sum[:])
}

func postDocument(record *core.Record) any { return communitymention.BodyDocument(record) }
