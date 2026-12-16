-- rerun = 1: the job was re-queued while it was running (e.g. a re-summarize
-- requested while the paper is being summarized). When the running attempt
-- ends, the job goes back to pending instead of done/failed, so the request
-- is neither lost nor run twice at the same time (store.RequeueJob).
ALTER TABLE jobs ADD COLUMN rerun INTEGER NOT NULL DEFAULT 0;
