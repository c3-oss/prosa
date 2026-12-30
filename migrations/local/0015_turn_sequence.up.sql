-- Reserve IDs once per import without rebuilding the transcript or its FTS index.
CREATE TABLE turn_sequence (
    singleton INTEGER PRIMARY KEY CHECK (singleton = 1),
    last_id INTEGER NOT NULL
);
INSERT INTO turn_sequence SELECT 1, COALESCE(MAX(id), 0) FROM turns;
