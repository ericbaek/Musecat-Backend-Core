package community

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tools/types"

	"github.com/ericbaek/musecat-backend-core/service/communitymention"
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
		stats, runErr := runDueTranslations(context.Background(), app, translator, time.Now)
		if runErr != nil {
			app.Logger().Error("community translation cron failed", slog.String("error", runErr.Error()))
			return
		}
		if stats.processed > 0 {
			app.Logger().Info("community translation cron completed", slog.Int("processed", stats.processed), slog.Int("providerFailures", stats.failures), slog.Int("expired", stats.expired))
		}
	}); err != nil {
		app.Logger().Error("failed to register community translation cron", slog.String("error", err.Error()))
	}
}

// resetTranslation preserves the original edit deadline on both posts and comments.
func resetTranslation(record *core.Record, source SourceContent, now time.Time) {
	record.Set("translation_status", "pending")
	record.Set("translation_attempts", 0)
	record.Set("translation_started_at", "")
	record.Set("translated_at", "")
	record.Set("translation_error", "")
	record.Set("translations", TranslationResult{})
	record.Set("original_hash", contentHash(source.Title, source.Body))
	if source.empty() {
		record.Set("translation_status", "ready")
		record.Set("translated_at", now)
	}
}

type translationStats struct {
	processed int
	failures  int
	expired   int
}

// RunDueTranslations runs one batch at a supplied time for manual runs and tests.
// Scheduled runs read the clock for each claim and completion so slow provider
// calls do not age the leases of jobs still waiting in the same batch.
func RunDueTranslations(ctx context.Context, app core.App, translator Translator, now time.Time) (int, error) {
	stats, err := runDueTranslations(ctx, app, translator, func() time.Time { return now })
	return stats.processed, err
}

func runDueTranslations(ctx context.Context, app core.App, translator Translator, clock func() time.Time) (translationStats, error) {
	var stats translationStats
	if translator == nil {
		return stats, fmt.Errorf("translator is required")
	}
	posts := runDueCollectionTranslations(ctx, app, translator, clock, CollectionPost, &stats)
	comments := runDueCollectionTranslations(ctx, app, translator, clock, CollectionComment, &stats)
	return stats, errors.Join(posts, comments)
}

func runDueCollectionTranslations(ctx context.Context, app core.App, translator Translator, clock func() time.Time, collection string, stats *translationStats) error {
	records, err := dueTranslations(app, collection, clock().UTC(), translationBatchSize)
	if err != nil {
		return fmt.Errorf("list due community translations: %w", err)
	}

	var runErrors []error
	for _, candidate := range records {
		if err := ctx.Err(); err != nil {
			return errors.Join(append(runErrors, err)...)
		}
		claim, err := claimTranslation(app, collection, candidate.Id, clock)
		if err != nil {
			runErrors = append(runErrors, err)
			continue
		}
		if claim == nil {
			continue
		}
		if claim.expired {
			stats.expired++
			stats.processed++
			continue
		}

		result := TranslationResult{}
		if !claim.source.empty() {
			callCtx, cancel := context.WithTimeout(ctx, 35*time.Second)
			result, err = translator.Translate(callCtx, claim.source)
			cancel()
		}
		if err != nil {
			stats.failures++
			err = failTranslation(app, collection, candidate.Id, claim.hash, claim.attempt, clock().UTC(), err)
		} else {
			err = completeTranslation(app, collection, candidate.Id, claim.hash, claim.attempt, result, clock().UTC())
		}
		if err != nil {
			runErrors = append(runErrors, err)
			continue
		}
		stats.processed++
	}
	return errors.Join(runErrors...)
}

// Return nil only for content that disappeared or is no longer active.
func activeTranslationRecord(tx core.App, collection, id string) (*core.Record, error) {
	record, err := tx.FindRecordById(collection, id)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && record.GetString("status") != "active") {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if collection == CollectionComment {
		post, err := activeTranslationRecord(tx, CollectionPost, record.GetString("post"))
		if err != nil || post == nil {
			return nil, err
		}
	}
	return record, nil
}

func translationSource(record *core.Record) SourceContent {
	body := record.GetString("body")
	if record.Collection().Name == CollectionPost {
		body = communitymention.Body(record)
	}
	source := SourceContent{Title: record.GetString("title"), Body: body}
	if record.Collection().Name == CollectionPost {
		source.locale = detectOriginal(source, communitymention.Read(record))
	}
	return source
}

type translationClaim struct {
	mentions []communitymention.Mention
	source   SourceContent
	hash     string
	attempt  int
	expired  bool
}

func claimTranslation(app core.App, collection, id string, clock func() time.Time) (*translationClaim, error) {
	var claim *translationClaim
	err := app.RunInTransaction(func(tx core.App) error {
		record, err := activeTranslationRecord(tx, collection, id)
		if err != nil || record == nil {
			return err
		}
		if !inTranslationWindow(record) {
			return nil
		}
		now := clock().UTC()
		if record.GetDateTime("translate_after").Time().After(now) {
			return nil
		}
		attempts := record.GetInt("translation_attempts")
		switch record.GetString("translation_status") {
		case "pending", "failed":
			if attempts >= maxTranslationAttempts {
				return nil
			}
		case "processing":
			started := record.GetDateTime("translation_started_at").Time()
			if started.IsZero() || started.After(now.Add(-translationLease)) {
				return nil
			}
			if attempts >= maxTranslationAttempts {
				claim = &translationClaim{expired: true}
				return saveTranslationFailure(tx, record, now, "final translation lease expired")
			}
		default:
			return nil
		}
		source := translationSource(record)
		claim = &translationClaim{source: source, hash: contentHash(source.Title, source.Body), attempt: attempts + 1}
		if collection == CollectionPost {
			claim.mentions = communitymention.Read(record)
		}
		record.Set("translation_status", "processing")
		record.Set("translation_attempts", claim.attempt)
		record.Set("translation_started_at", now)
		record.Set("translation_error", "")
		record.Set("original_hash", claim.hash)
		if err := tx.Save(record); err != nil {
			return fmt.Errorf("claim translation %s: %w", id, err)
		}
		return nil
	})
	return claim, err
}

func completeTranslation(app core.App, collection, id, sourceHash string, attempt int, result TranslationResult, now time.Time) error {
	return app.RunInTransaction(func(tx core.App) error {
		record, err := activeTranslationRecord(tx, collection, id)
		if err != nil || record == nil {
			return err
		}
		if record.GetString("translation_status") != "processing" || record.GetInt("translation_attempts") != attempt || record.GetString("original_hash") != sourceHash {
			return nil
		}
		source := translationSource(record)
		currentHash := contentHash(source.Title, source.Body)
		if currentHash != sourceHash {
			resetTranslation(record, source, now)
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
		record, err := activeTranslationRecord(tx, collection, id)
		if err != nil || record == nil {
			return err
		}
		if record.GetString("translation_status") != "processing" || record.GetInt("translation_attempts") != attempt || record.GetString("original_hash") != sourceHash {
			return nil
		}
		return saveTranslationFailure(tx, record, now, cause.Error())
	})
}

func saveTranslationFailure(tx core.App, record *core.Record, now time.Time, message string) error {
	record.Set("translation_status", "failed")
	record.Set("translation_started_at", "")
	record.Set("translation_error", truncate(strings.TrimSpace(message), 2000))
	if attempt := record.GetInt("translation_attempts"); attempt < maxTranslationAttempts {
		record.Set("translate_after", now.Add(retryDelay(attempt)))
	}
	if err := tx.Save(record); err != nil {
		return fmt.Errorf("record translation failure %s: %w", record.Id, err)
	}
	return nil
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
	filter := "status = 'active' && translate_after <= {:now} && ((translation_attempts < {:max_attempts} && (translation_status = 'pending' || translation_status = 'failed')) || (translation_status = 'processing' && translation_started_at != '' && translation_started_at <= {:stale_before}))"
	if collection == CollectionComment {
		filter += " && post.status = 'active'"
	}
	now = now.UTC()
	staleBefore := now.Add(-translationLease)
	start, end, err := translationWindow()
	if err != nil {
		return nil, err
	}
	params := dbx.Params{"max_attempts": maxTranslationAttempts, "now": now.Format(types.DefaultDateLayout), "stale_before": staleBefore.Format(types.DefaultDateLayout)}
	if !start.IsZero() {
		filter += " && created >= {:window_start} && created < {:window_end}"
		const layout = "2006-01-02 15:04:05.000Z"
		params["window_start"], params["window_end"] = start.Format(layout), end.Format(layout)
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
	claim, err := claimTranslation(app, collection, id, func() time.Time { return now })
	if err != nil || claim == nil || claim.expired {
		return SourceContent{}, nil, err
	}
	source, hash, attempt := claim.source, claim.hash, claim.attempt
	finish := func(result TranslationResult, cause error) error {
		if cause != nil {
			return failTranslation(app, collection, id, hash, attempt, time.Now().UTC(), cause)
		}
		return completeTranslation(app, collection, id, hash, attempt, result, time.Now().UTC())
	}
	if source.empty() {
		return SourceContent{}, nil, finish(TranslationResult{}, nil)
	}
	mentions := claim.mentions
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
		if len(result) != len(feedLocales)-1 {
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
