-- Error of the last fetch of a feed ('' if it succeeded), shown in the feeds view.
ALTER TABLE feed_state ADD COLUMN last_error TEXT NOT NULL DEFAULT '';
ALTER TABLE feed_state ADD COLUMN last_error_at INTEGER NOT NULL DEFAULT 0;
