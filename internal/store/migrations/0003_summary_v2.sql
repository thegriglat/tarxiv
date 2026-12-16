-- Summary fields of prompt v2 (docs/PROMPTS.md): topic, kind,
-- level (1–5, 0 = summary made before v2), prerequisites.
-- novelty and evidence are no longer produced: the columns stay (SQLite
-- DROP COLUMN rewrites the table) but are written as '' from now on.
-- Old summaries keep their prompt_hash, so `tarxiv resummarize --stale`
-- redoes them with the new prompt.
ALTER TABLE summaries ADD COLUMN topic TEXT NOT NULL DEFAULT '';
ALTER TABLE summaries ADD COLUMN kind TEXT NOT NULL DEFAULT '';
ALTER TABLE summaries ADD COLUMN level INTEGER NOT NULL DEFAULT 0;
ALTER TABLE summaries ADD COLUMN prerequisites_json TEXT NOT NULL DEFAULT '[]';
