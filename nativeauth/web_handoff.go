package nativeauth

import "github.com/pocketbase/pocketbase/core"

// InstallWebHandoffSchema is shared by fresh Core and guarded Full migrations.
// It changes neither existing session rows nor user/profile/domain data.
// The native-to-web session handoff it served was removed; the table stays
// because deployed databases already have it and migrations are append-only.
func InstallWebHandoffSchema(app core.App) error {
	if _, err := app.DB().NewQuery("SELECT id, client FROM native_auth_session LIMIT 0").Execute(); err != nil {
		return err
	}
	return app.RunInTransaction(func(tx core.App) error {
		for _, statement := range []string{
			`CREATE TABLE IF NOT EXISTS native_auth_web_code (hash TEXT PRIMARY KEY, session_id TEXT NOT NULL REFERENCES native_auth_session(id) ON DELETE CASCADE, user_id TEXT NOT NULL, client TEXT NOT NULL, issuer TEXT NOT NULL, challenge TEXT NOT NULL, expires INTEGER NOT NULL, consumed INTEGER NOT NULL DEFAULT 0)`,
			`CREATE INDEX IF NOT EXISTS idx_native_web_code_expiry ON native_auth_web_code(expires)`,
		} {
			if _, err := tx.DB().NewQuery(statement).Execute(); err != nil {
				return err
			}
		}
		return nil
	})
}
