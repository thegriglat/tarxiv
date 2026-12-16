-- tarxiv schema v1. All timestamps are INTEGER unix seconds (UTC), 0 = unknown.

CREATE TABLE papers (
    num          INTEGER PRIMARY KEY,           -- stable rowid, used as papers_fts rowid
    id           TEXT    NOT NULL UNIQUE,       -- arXiv id without version: 2412.01234
    version      INTEGER NOT NULL DEFAULT 1,
    title        TEXT    NOT NULL,
    authors_json TEXT    NOT NULL DEFAULT '[]',
    abstract     TEXT    NOT NULL DEFAULT '',
    primary_cat  TEXT    NOT NULL DEFAULT '',
    cats_json    TEXT    NOT NULL DEFAULT '[]',
    published_at INTEGER NOT NULL DEFAULT 0,    -- submittedDate of v1; list sort key
    updated_at   INTEGER NOT NULL DEFAULT 0,
    pdf_url      TEXT    NOT NULL DEFAULT '',
    fetched_at   INTEGER NOT NULL DEFAULT 0,
    status       TEXT    NOT NULL DEFAULT 'new' CHECK (status IN ('new', 'later', 'seen')),
    favorite     INTEGER NOT NULL DEFAULT 0 CHECK (favorite IN (0, 1))
);
CREATE INDEX papers_published ON papers (published_at DESC, id DESC);
CREATE INDEX papers_status ON papers (status);
CREATE INDEX papers_favorite ON papers (favorite) WHERE favorite = 1;

CREATE TABLE feed_papers (
    feed     TEXT NOT NULL,
    paper_id TEXT NOT NULL REFERENCES papers (id) ON DELETE CASCADE,
    PRIMARY KEY (feed, paper_id)
) WITHOUT ROWID;
CREATE INDEX feed_papers_paper ON feed_papers (paper_id);

CREATE TABLE feed_state (
    feed              TEXT PRIMARY KEY,
    last_fetch_at     INTEGER NOT NULL DEFAULT 0,
    last_submitted_at INTEGER NOT NULL DEFAULT 0
) WITHOUT ROWID;

CREATE TABLE files (
    paper_id   TEXT PRIMARY KEY REFERENCES papers (id) ON DELETE CASCADE,
    pdf_path   TEXT NOT NULL DEFAULT '',
    pdf_state  TEXT NOT NULL DEFAULT 'none' CHECK (pdf_state IN ('none', 'downloading', 'ready', 'error')),
    pdf_error  TEXT NOT NULL DEFAULT '',
    text_path  TEXT NOT NULL DEFAULT '',
    text_state TEXT NOT NULL DEFAULT 'none' CHECK (text_state IN ('none', 'downloading', 'ready', 'error')),
    text_error TEXT NOT NULL DEFAULT '',
    updated_at INTEGER NOT NULL DEFAULT 0
) WITHOUT ROWID;

CREATE TABLE summaries (
    paper_id     TEXT PRIMARY KEY REFERENCES papers (id) ON DELETE CASCADE,
    one_liner    TEXT NOT NULL,
    problem      TEXT NOT NULL DEFAULT '',
    approach     TEXT NOT NULL DEFAULT '',
    results_json TEXT NOT NULL DEFAULT '[]',
    novelty      TEXT NOT NULL DEFAULT '',
    evidence     TEXT NOT NULL DEFAULT '',
    read_if      TEXT NOT NULL DEFAULT '',
    source       TEXT NOT NULL CHECK (source IN ('pdf', 'abstract')),
    model        TEXT NOT NULL DEFAULT '',
    prompt_hash  TEXT NOT NULL DEFAULT '',
    created_at   INTEGER NOT NULL DEFAULT 0
) WITHOUT ROWID;
CREATE INDEX summaries_prompt_hash ON summaries (prompt_hash);

-- Tag dictionary. A suggested tag without a row here is pending.
-- An alias row is accepted and points to its (accepted) target.
CREATE TABLE tags (
    name     TEXT PRIMARY KEY,
    state    TEXT NOT NULL CHECK (state IN ('accepted', 'rejected')),
    alias_of TEXT REFERENCES tags (name) ON DELETE SET NULL
) WITHOUT ROWID;

-- LLM-suggested tags. Accepted tags of a paper = tag_suggestions JOIN tags(state='accepted').
CREATE TABLE tag_suggestions (
    paper_id TEXT NOT NULL REFERENCES papers (id) ON DELETE CASCADE,
    tag      TEXT NOT NULL,
    PRIMARY KEY (paper_id, tag)
) WITHOUT ROWID;
CREATE INDEX tag_suggestions_tag ON tag_suggestions (tag);

CREATE TABLE jobs (
    id          INTEGER PRIMARY KEY,
    paper_id    TEXT    NOT NULL REFERENCES papers (id) ON DELETE CASCADE,
    stage       TEXT    NOT NULL CHECK (stage IN ('download', 'extract', 'summarize', 'embed')),
    state       TEXT    NOT NULL DEFAULT 'pending' CHECK (state IN ('pending', 'running', 'done', 'failed')),
    priority    INTEGER NOT NULL DEFAULT 0,
    attempts    INTEGER NOT NULL DEFAULT 0,
    next_run_at INTEGER NOT NULL DEFAULT 0,
    error       TEXT    NOT NULL DEFAULT '',
    created_at  INTEGER NOT NULL DEFAULT 0,
    updated_at  INTEGER NOT NULL DEFAULT 0,
    UNIQUE (paper_id, stage)
);
CREATE INDEX jobs_claim ON jobs (stage, state, priority DESC, next_run_at);

-- Full-text index over title, abstract and summary; rowid = papers.num.
CREATE VIRTUAL TABLE papers_fts USING fts5 (
    title, abstract, one_liner, summary,
    tokenize = 'unicode61 remove_diacritics 2'
);

-- Summary embeddings (bge-m3, 1024 dims), cosine distance.
CREATE VIRTUAL TABLE paper_vec USING vec0 (
    paper_id TEXT PRIMARY KEY,
    embedding float[1024] distance_metric=cosine
);
