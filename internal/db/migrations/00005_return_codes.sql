-- Códigos para que un invitado vuelva a su lugar (con el mismo apodo) si
-- perdió la sesión. Solo se guarda el SHA-256. Un invitado puede tener varios
-- (uno por navegador, o los que le genere el admin).

-- +goose Up
CREATE TABLE return_codes (
    code_hash  TEXT PRIMARY KEY,
    user_id    INTEGER  NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    created_at DATETIME NOT NULL
);
CREATE INDEX return_codes_user ON return_codes(user_id);

-- +goose Down
DROP TABLE return_codes;
