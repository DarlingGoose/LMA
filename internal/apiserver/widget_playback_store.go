package apiserver

import (
	"context"
	"database/sql"
	"time"
)

const (
	widgetPlaybackIdleTTL     = 5 * time.Minute
	widgetPlaybackMaxTTL      = 24 * time.Hour
	widgetPlaybackRenewBefore = 30 * time.Second

	widgetPlaybackMaxSessions   = 5
	widgetPlaybackMaxConcurrent = 6
)

func migrateWidgetPlaybackSessions(
	ctx context.Context,
	db *sql.DB,
) error {
	_, err := db.ExecContext(ctx, `
        CREATE TABLE IF NOT EXISTS
            lma_widget_playback_sessions (
            session_id CHAR(36) NOT NULL PRIMARY KEY,
            owner_user_id VARCHAR(36) NOT NULL,
            owner_slot TINYINT UNSIGNED NOT NULL,

            connector_id VARCHAR(64) NOT NULL,
            plugin_id VARCHAR(128) NOT NULL,
            widget_id VARCHAR(128) NOT NULL,
            resource_id VARCHAR(128) NOT NULL,
            revision INT NOT NULL,
            item_id VARCHAR(128) NOT NULL,

            parameters_json TEXT NOT NULL,
            state_json TEXT NOT NULL,

            authorization_ciphertext BLOB NULL,
            authorization_expires_at DATETIME(6) NULL,

            renewal_lease_token CHAR(36) NULL,
            renewal_lease_until DATETIME(6) NULL,

            created_at DATETIME(6) NOT NULL,
            last_accessed_at DATETIME(6) NOT NULL,
            expires_at DATETIME(6) NOT NULL,

            UNIQUE KEY idx_playback_owner_slot (
                owner_user_id, owner_slot
            ),

            INDEX idx_playback_expiration (
                expires_at, last_accessed_at
            ),

            INDEX idx_playback_connector (
                connector_id
            )
        ) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4
    `)

	return err
}

func migrateWidgetPlaybackRequests(
	ctx context.Context,
	db *sql.DB,
) error {
	_, err := db.ExecContext(ctx, `
		CREATE TABLE IF NOT EXISTS
			lma_widget_playback_requests (
			lease_id CHAR(36) NOT NULL PRIMARY KEY,
			session_id CHAR(36) NOT NULL,
			request_slot TINYINT UNSIGNED NOT NULL,
			created_at DATETIME(6) NOT NULL,
			expires_at DATETIME(6) NOT NULL,

			UNIQUE KEY idx_playback_request_slot (
				session_id, request_slot
			),

			INDEX idx_playback_request_expiry (
				expires_at
			),

			CONSTRAINT fk_playback_request_session
				FOREIGN KEY (session_id)
				REFERENCES lma_widget_playback_sessions (
					session_id
				)
				ON DELETE CASCADE
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4
	`)

	return err
}
