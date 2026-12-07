CREATE TABLE IF NOT EXISTS loadtrace_fixture (
    id int PRIMARY KEY,
    category int NOT NULL,
    amount int NOT NULL
);
INSERT INTO loadtrace_fixture
SELECT id, id % 32, id % 500
FROM generate_series(1, 20000) AS series(id)
ON CONFLICT DO NOTHING;
ANALYZE loadtrace_fixture;
