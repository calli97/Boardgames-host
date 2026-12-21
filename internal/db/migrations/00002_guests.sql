-- Invitados (D-09): rol "guest" y nombre visible único.
-- SQLite no permite cambiar un CHECK: se rearma la tabla. Va sin
-- transacción de goose para poder apagar las foreign keys (si no, borrar la
-- tabla vieja borraría en cascada las sesiones).

-- +goose NO TRANSACTION
-- +goose Up
PRAGMA foreign_keys = OFF;
BEGIN;
CREATE TABLE users_new (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    username      TEXT    NOT NULL UNIQUE COLLATE NOCASE,
    display_name  TEXT    NOT NULL COLLATE NOCASE,
    password_hash TEXT    NOT NULL DEFAULT '',
    role          TEXT    NOT NULL DEFAULT 'player' CHECK (role IN ('admin', 'player', 'guest')),
    disabled      INTEGER NOT NULL DEFAULT 0,
    created_at    DATETIME NOT NULL
);
INSERT INTO users_new (id, username, display_name, password_hash, role, disabled, created_at)
    SELECT id, username, CASE WHEN display_name = '' THEN username ELSE display_name END,
           password_hash, role, disabled, created_at FROM users;
DROP TABLE users;
ALTER TABLE users_new RENAME TO users;
CREATE UNIQUE INDEX users_display_name ON users(display_name COLLATE NOCASE);
COMMIT;
PRAGMA foreign_keys = ON;

-- +goose Down
PRAGMA foreign_keys = OFF;
BEGIN;
DELETE FROM users WHERE role = 'guest';
CREATE TABLE users_old (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    username      TEXT    NOT NULL UNIQUE COLLATE NOCASE,
    display_name  TEXT    NOT NULL DEFAULT '',
    password_hash TEXT    NOT NULL DEFAULT '',
    role          TEXT    NOT NULL DEFAULT 'player' CHECK (role IN ('admin', 'player')),
    disabled      INTEGER NOT NULL DEFAULT 0,
    created_at    DATETIME NOT NULL
);
INSERT INTO users_old SELECT id, username, display_name, password_hash, role, disabled, created_at FROM users;
DROP TABLE users;
ALTER TABLE users_old RENAME TO users;
COMMIT;
PRAGMA foreign_keys = ON;
