-- Juegos instalados (D-12, D-13, D-18): uno por owner/repo/versión,
-- fijado por tag y SHA-256 del zip.

-- +goose Up
CREATE TABLE games (
    id             INTEGER PRIMARY KEY AUTOINCREMENT,
    owner          TEXT     NOT NULL, -- en minúsculas
    repo           TEXT     NOT NULL, -- en minúsculas
    tag            TEXT     NOT NULL,
    version        TEXT     NOT NULL,
    sha256         TEXT     NOT NULL,
    manifest       TEXT     NOT NULL, -- JSON de boardgame.json
    path           TEXT     NOT NULL, -- carpeta extraída
    installed_at   DATETIME NOT NULL,
    trusted_author INTEGER  NOT NULL DEFAULT 0, -- el admin confirmó al autor
    UNIQUE (owner, repo, version)
);
CREATE INDEX games_owner ON games(owner);

-- +goose Down
DROP TABLE games;
