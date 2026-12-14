-- Pipeline attachment selection and job resource metrics.
ALTER TABLE pipelines ADD COLUMN attachments TEXT NOT NULL DEFAULT '[]';
ALTER TABLE jobs ADD COLUMN duration_seconds REAL NOT NULL DEFAULT 0;
ALTER TABLE jobs ADD COLUMN peak_memory_bytes INTEGER NOT NULL DEFAULT 0;
