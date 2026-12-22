-- Partidas guardadas: el admin puede dejar una partida a medias y seguir con
-- otra. parked = 1 es una partida sin terminar que ya no está en la sala, así
-- que al arrancar el host no la prepara solo; se carga desde la Sala.

-- +goose Up
ALTER TABLE matches ADD COLUMN parked INTEGER NOT NULL DEFAULT 0;
CREATE INDEX matches_saved ON matches(game_id, phase, updated_at);

-- +goose Down
DROP INDEX matches_saved;
ALTER TABLE matches DROP COLUMN parked;
