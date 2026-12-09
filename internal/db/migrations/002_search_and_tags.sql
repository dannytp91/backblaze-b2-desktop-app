CREATE TABLE files_index (
    id UUID PRIMARY KEY,
    account_id UUID NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    bucket_name TEXT NOT NULL,
    object_key TEXT NOT NULL,
    file_id TEXT NOT NULL DEFAULT '',
    content_type TEXT NOT NULL DEFAULT '',
    size_bytes BIGINT NOT NULL DEFAULT 0,
    upload_timestamp TIMESTAMPTZ,
    extracted_text TEXT NOT NULL DEFAULT '',
    search_vector tsvector GENERATED ALWAYS AS (
        setweight(to_tsvector('simple', coalesce(object_key, '')), 'A') ||
        setweight(to_tsvector('simple', coalesce(content_type, '')), 'B') ||
        setweight(to_tsvector('simple', coalesce(extracted_text, '')), 'C')
    ) STORED,
    indexed_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (account_id, bucket_name, object_key)
);

CREATE INDEX idx_files_index_search_vector ON files_index USING GIN (search_vector);
CREATE INDEX idx_files_index_account_bucket ON files_index (account_id, bucket_name);

CREATE TABLE file_tags (
    file_index_id UUID NOT NULL REFERENCES files_index(id) ON DELETE CASCADE,
    tag TEXT NOT NULL,
    source TEXT NOT NULL CHECK (source IN ('rule', 'manual')),
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (file_index_id, tag)
);

CREATE INDEX idx_file_tags_tag ON file_tags (tag);
