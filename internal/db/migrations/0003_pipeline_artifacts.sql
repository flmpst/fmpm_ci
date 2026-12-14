-- Pipeline-level build concerns moved out of the recipe (which stays
-- pkgbuilder-compatible): artifact globs and per-pipeline job timeout.
ALTER TABLE pipelines ADD COLUMN artifacts TEXT NOT NULL DEFAULT '[]';
ALTER TABLE pipelines ADD COLUMN timeout_seconds INTEGER NOT NULL DEFAULT 21600;
