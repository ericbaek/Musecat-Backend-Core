package community

import (
	"context"
	"errors"
	"fmt"
	"github.com/ericbaek/musecat-backend-core/service/communitymention"
	"log/slog"
	"strings"
	"time"

	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"
)

const (
	TranslationCronJobID   = "__communityPostTranslation__"
	TranslationCronExprUTC = "* * * * *"
	translationBatchSize   = 25
	maxTranslationAttempts = 5
	translationLease       = 10 * time.Minute
)

// RegisterTranslationCron schedules the domain worker with an injected provider.
// A nil provider leaves the job disabled. Executables own provider selection.
func RegisterTranslationCron(app core.App, translator Translator) {
	if translator == nil {
		return
	}
	// A pull worker claims a single job only when connected. Never register a
	// second, timer-driven consumer for the same provider.
	if pull, ok := translator.(interface {
		BindMaskedTranslationQueue(func() (SourceContent, func(TranslationResult, error) error, error))
	}); ok {
		pull.BindMaskedTranslationQueue(func() (SourceContent, func(TranslationResult, error) error, error) {
			return nextTranslation(app, time.Now().UTC())
		})
		return
	}
	if err := app.Cron().Add(TranslationCronJobID, TranslationCronExprUTC, func() {
		processed, runErr := RunDueTranslations(context.Background(), app, translator, time.Now().UTC())
		if runErr != nil {
			app.Logger().Error("community translation cron failed", slog.String("error", runErr.Error()))
			return
		}
		if processed > 0 {
			app.Logger().Info("community translation cron completed", slog.Int("processed", processed))
		}
	}); err != nil {
		app.Logger().Error("failed to register community translation cron", slog.String("error", err.Error()))
	}
}

// RunDueTranslations claims due posts in a short transaction, performs the
// external translation call outside the transaction, and then atomically saves
// the result. It is exported so tests and operators can run the same worker.
func RunDueTranslations(ctx context.Context, app core.App, translator Translator, now time.Time) (int, error) {
	if translator == nil {
		return 0, fmt.Errorf("translator is required")
	}
	posts, postErr := runDueCollectionTranslations(ctx, app, translator, now, CollectionPost)
	comments, commentErr := runDueCollectionTranslations(ctx, app, translator, now, CollectionComment)
	return posts + comments, errors.Join(postErr, commentErr)
}

func runDueCollectionTranslations(ctx context.Context, app core.App, translator Translator, now time.Time, collection string) (int, error) {
	records, err := dueTranslations(app, collection, now.UTC(), translationBatchSize)
	if err != nil {
		return 0, fmt.Errorf("list due community translations: %w", err)
	}

	processed := 0
	var runErrors []error
	for _, candidate := range records {
		claimed, source, sourceHash, attempt, err := claimTranslation(app, collection, candidate.Id, now)
		if err != nil {
			runErrors = append(runErrors, err)
			continue
		}
		if !claimed {
			continue
		}

		if strings.TrimSpace(source.Title) == "" && strings.TrimSpace(source.Body) == "" {
			if err := completeTranslation(app, collection, candidate.Id, sourceHash, attempt, TranslationResult{}, now); err != nil {
				runErrors = append(runErrors, err)
			} else {
				processed++
			}
			continue
		}
		callCtx, cancel := context.WithTimeout(ctx, 35*time.Second)
		result, callErr := translator.Translate(callCtx, source)
		cancel()
		if callErr != nil {
			if err := failTranslation(app, collection, candidate.Id, sourceHash, attempt, now, callErr); err != nil {
				runErrors = append(runErrors, err)
			} else {
				processed++
			}
			continue
		}
		if err := completeTranslation(app, collection, candidate.Id, sourceHash, attempt, result, now); err != nil {
			runErrors = append(runErrors, err)
			continue
		}
		processed++
	}
	return processed, errors.Join(runErrors...)
}

func claimTranslation(app core.App, collection, id string, now time.Time) (bool, SourceContent, string, int, error) {
	var source SourceContent
	var sourceHash string
	attempt := 0
	claimed := false
	err := app.RunInTransaction(func(tx core.App) error {
		record, err := tx.FindRecordById(collection, id)
		if err != nil {
			return nil
		}
		if collection == CollectionComment && activePost(tx, record.GetString("post")) != nil {
			return nil
		}
		if !inTranslationWindow(record) || !translationClaimable(record, now) {
			return nil
		}
		body := record.GetString("body")
		if collection == CollectionPost {
			body = communitymention.Body(record)
		}
		source = SourceContent{Title: record.GetString("title"), Body: body}
		if collection == CollectionPost {
			source.locale = detectOriginal(source, communitymention.Read(record))
		}
		sourceHash = contentHash(source.Title, source.Body)
		attempt = record.GetInt("translation_attempts") + 1
		if attempt > maxTranslationAttempts { // the last lease expired without a result
			record.Set("translation_status", "failed")
			record.Set("translation_started_at", "")
			record.Set("translation_error", "translation lease expired")
			return tx.Save(record)
		}
		record.Set("translation_status", "processing")
		record.Set("translation_attempts", attempt)
		record.Set("translation_started_at", now)
		record.Set("translation_error", "")
		record.Set("original_hash", sourceHash)
		if err := tx.Save(record); err != nil {
			return fmt.Errorf("claim translation %s: %w", id, err)
		}
		claimed = true
		return nil
	})
	return claimed, source, sourceHash, attempt, err
}

func translationClaimable(record *core.Record, now time.Time) bool {
	if record == nil || record.GetString("status") != "active" || (record.GetInt("translation_attempts") >= maxTranslationAttempts && record.GetString("translation_status") != "processing") {
		return false
	}
	if record.GetDateTime("translate_after").Time().UTC().After(now) {
		return false
	}
	switch record.GetString("translation_status") {
	case "pending", "failed":
		return true
	case "processing":
		started := record.GetDateTime("translation_started_at").Time().UTC()
		return !started.IsZero() && !started.After(now.Add(-translationLease))
	default:
		return false
	}
}

func completeTranslation(app core.App, collection, id, sourceHash string, attempt int, result TranslationResult, now time.Time) error {
	return app.RunInTransaction(func(tx core.App) error {
		record, err := tx.FindRecordById(collection, id)
		if err != nil {
			return fmt.Errorf("reload translated post %s: %w", id, err)
		}
		if collection == CollectionComment && activePost(tx, record.GetString("post")) != nil {
			return nil
		}
		if record.GetString("status") != "active" || record.GetString("translation_status") != "processing" || record.GetInt("translation_attempts") != attempt {
			return nil
		}
		body := record.GetString("body")
		if collection == CollectionPost {
			body = communitymention.Body(record)
		}
		currentHash := contentHash(record.GetString("title"), body)
		if currentHash != sourceHash || record.GetString("original_hash") != sourceHash {
			record.Set("translation_status", "pending")
			record.Set("translation_attempts", 0)
			record.Set("translation_started_at", "")
			record.Set("translation_error", "source changed while translating")
			return tx.Save(record)
		}
		record.Set("translations", result)
		record.Set("translation_status", "ready")
		record.Set("translation_started_at", "")
		record.Set("translated_at", now)
		record.Set("translation_error", "")
		if err := tx.Save(record); err != nil {
			return fmt.Errorf("save translation %s: %w", id, err)
		}
		return nil
	})
}

func failTranslation(app core.App, collection, id, sourceHash string, attempt int, now time.Time, cause error) error {
	return app.RunInTransaction(func(tx core.App) error {
		record, err := tx.FindRecordById(collection, id)
		if err != nil {
			return fmt.Errorf("reload failed translation %s: %w", id, err)
		}
		if collection == CollectionComment && activePost(tx, record.GetString("post")) != nil {
			return nil
		}
		if record.GetString("status") != "active" || record.GetString("translation_status") != "processing" || record.GetInt("translation_attempts") != attempt || record.GetString("original_hash") != sourceHash {
			return nil
		}
		record.Set("translation_status", "failed")
		record.Set("translation_started_at", "")
		record.Set("translation_error", truncate(strings.TrimSpace(cause.Error()), 2000))
		if attempt < maxTranslationAttempts {
			record.Set("translate_after", now.Add(retryDelay(attempt)))
		}
		if err := tx.Save(record); err != nil {
			return fmt.Errorf("record translation failure %s: %w", id, err)
		}
		return nil
	})
}

func retryDelay(attempt int) time.Duration {
	switch attempt {
	case 1:
		return time.Minute
	case 2:
		return 5 * time.Minute
	case 3:
		return 15 * time.Minute
	default:
		return time.Hour
	}
}

func dueTranslations(app core.App, collection string, now time.Time, limit int) ([]*core.Record, error) {
	filter := "status = 'active' && translate_after <= {:now} && ((translation_attempts < {:max_attempts} && (translation_status = 'pending' || translation_status = 'failed')) || (translation_status = 'processing' && translation_started_at <= {:stale_before}))"
	if collection == CollectionComment {
		filter += " && post.status = 'active'"
	}
	now = now.UTC()
	staleBefore := now.Add(-translationLease)
	start, end, err := translationWindow()
	if err != nil {
		return nil, err
	}
	params := dbx.Params{"max_attempts": maxTranslationAttempts, "now": now, "stale_before": staleBefore}
	if !start.IsZero() {
		filter += " && created >= {:window_start}"
		const layout = "2006-01-02 15:04:05.000Z"
		params["window_start"] = start.Format(layout)
		if !end.IsZero() {
			filter += " && created < {:window_end}"
			params["window_end"] = end.Format(layout)
		}
	}
	return app.FindRecordsByFilter(
		collection,
		filter,
		"translate_after",
		limit,
		0,
		params,
	)
}

// Return only source text and an attempt-bound completion function. A process
// restart leaves the existing DB lease to expire; no source is logged or queued twice.
func nextTranslation(app core.App, now time.Time) (SourceContent, func(TranslationResult, error) error, error) {
	var collection string
	var record *core.Record
	for _, name := range []string{CollectionPost, CollectionComment} {
		rows, err := dueTranslations(app, name, now, 1)
		if err != nil {
			return SourceContent{}, nil, err
		}
		if len(rows) > 0 && (record == nil || rows[0].GetString("translate_after") < record.GetString("translate_after")) {
			collection, record = name, rows[0]
		}
	}
	if record == nil {
		return SourceContent{}, nil, nil
	}
	id := record.Id
	claimed, source, hash, attempt, err := claimTranslation(app, collection, id, now)
	if err != nil || !claimed {
		return SourceContent{}, nil, err
	}
	finish := func(result TranslationResult, cause error) error {
		if cause != nil {
			return failTranslation(app, collection, id, hash, attempt, time.Now().UTC(), cause)
		}
		return completeTranslation(app, collection, id, hash, attempt, result, time.Now().UTC())
	}
	if strings.TrimSpace(source.Title) == "" && strings.TrimSpace(source.Body) == "" {
		return SourceContent{}, nil, finish(TranslationResult{}, nil)
	}
	var mentions []communitymention.Mention
	if collection == CollectionPost {
		mentions = communitymention.Read(record)
	}
	title, err := maskField("T", source.Title, nil)
	if err != nil {
		return SourceContent{}, nil, finish(nil, err)
	}
	body, err := maskField("B", source.Body, mentions)
	if err != nil {
		return SourceContent{}, nil, finish(nil, err)
	}
	masked := SourceContent{Title: title.text, Body: body.text}
	restore := func(result TranslationResult, cause error) error {
		if cause != nil {
			return finish(nil, cause)
		}
		restored := TranslationResult{}
		if len(result) != 2 {
			return finish(nil, errMaskedText)
		}
		for _, locale := range TranslationTargets(SourceLocale(masked)) {
			content, ok := result[locale]
			if !ok {
				return finish(nil, errMaskedText)
			}
			t, err := title.restore(content.Title)
			if err != nil {
				return finish(nil, err)
			}
			b, err := body.restore(content.Body)
			if err != nil {
				return finish(nil, err)
			}
			if (strings.TrimSpace(t) == "") != (strings.TrimSpace(source.Title) == "") || (strings.TrimSpace(b) == "") != (strings.TrimSpace(source.Body) == "") {
				return finish(nil, errors.New("translation changed required fields"))
			}
			restored[locale] = LocalizedContent{Title: t, Body: b}
		}
		return finish(restored, nil)
	}
	return masked, restore, nil
}
