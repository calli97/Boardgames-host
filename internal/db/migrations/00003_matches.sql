-- Partidas (D-14): se guardan después de cada jugada para poder retomarlas
-- al reiniciar el host. La semilla inicial más la lista de jugadas alcanza
-- para repetir la partida exacta (auditoría).

-- +goose Up
CREATE TABLE matches (
    id           INTEGER PRIMARY KEY AUTOINCREMENT,
    game_id      TEXT     NOT NULL,
    game_version TEXT     NOT NULL,
    seed         TEXT     NOT NULL, -- hex, 32 bytes (ChaCha8)
    rng_state    BLOB     NOT NULL, -- estado actual del generador
    players      TEXT     NOT NULL, -- JSON: []Player
    user_ids     TEXT     NOT NULL, -- JSON: playerID → userID
    options      TEXT     NOT NULL, -- JSON
    state        TEXT     NOT NULL, -- JSON del estado del juego
    status       TEXT     NOT NULL, -- JSON: GameStatus
    seq          INTEGER  NOT NULL DEFAULT 0,
    phase        TEXT     NOT NULL CHECK (phase IN ('playing', 'over', 'aborted')),
    created_at   DATETIME NOT NULL,
    updated_at   DATETIME NOT NULL,
    finished_at  DATETIME
);
CREATE INDEX matches_phase ON matches(phase);

CREATE TABLE match_moves (
    match_id   INTEGER  NOT NULL REFERENCES matches(id) ON DELETE CASCADE,
    seq        INTEGER  NOT NULL,
    player_id  TEXT     NOT NULL,
    move       TEXT     NOT NULL, -- JSON
    created_at DATETIME NOT NULL,
    PRIMARY KEY (match_id, seq)
);

-- +goose Down
DROP TABLE match_moves;
DROP TABLE matches;
