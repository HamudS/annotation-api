CREATE TABLE projects (
    id         bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    slug       text NOT NULL UNIQUE,
    level      text NOT NULL CHECK (level IN ('nominal', 'ordinal', 'interval')),
    threshold  double precision NOT NULL CHECK (threshold >= 0 AND threshold <= 1),
    key_hash   bytea NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);

-- Every label ever received. Rows are only added: a correction is a newer row
-- for the same item and annotator, and a withdrawal is a row without a value.
-- What an annotator says now is their row with the latest labeled_at.
CREATE TABLE label_events (
    id          bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    project_id  bigint NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    item        text NOT NULL,
    annotator   text NOT NULL,
    value       text,
    labeled_at  timestamptz NOT NULL,
    received_at timestamptz NOT NULL DEFAULT now(),

    -- Makes it safe to send the same label twice. The index behind it also
    -- serves every read, which all start with the project, item and annotator.
    CONSTRAINT label_events_once
        UNIQUE NULLS NOT DISTINCT (project_id, item, annotator, labeled_at, value)
);
