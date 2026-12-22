// Package db abre la base SQLite del host (D-05) y corre las migraciones.
// Las migraciones son SQL versionado con goose (embebido en el binario);
// GORM se usa solo para las consultas.
package db

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/glebarez/sqlite"
	"github.com/pressly/goose/v3"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

//go:embed migrations/*.sql
var migrationsFS embed.FS

// FileName es el nombre de la base dentro de la carpeta de datos.
const FileName = "boardgames.db"

// Roles de usuario (D-08).
const (
	RoleAdmin  = "admin"
	RolePlayer = "player"
	RoleGuest  = "guest" // entró con un link de invitación, sin contraseña (D-09)
)

// User es un usuario del host.
type User struct {
	ID           int64     `gorm:"column:id;primaryKey" json:"id"`
	Username     string    `gorm:"column:username" json:"username"`
	DisplayName  string    `gorm:"column:display_name" json:"displayName"`
	PasswordHash string    `gorm:"column:password_hash" json:"-"`
	Role         string    `gorm:"column:role" json:"role"`
	Disabled     bool      `gorm:"column:disabled" json:"disabled"`
	CreatedAt    time.Time `gorm:"column:created_at" json:"createdAt"`
}

func (User) TableName() string { return "users" }

// Session es una sesión de login; solo se guarda el SHA-256 del token.
type Session struct {
	TokenHash  string    `gorm:"column:token_hash;primaryKey"`
	UserID     int64     `gorm:"column:user_id"`
	CreatedAt  time.Time `gorm:"column:created_at"`
	ExpiresAt  time.Time `gorm:"column:expires_at"`
	LastSeenAt time.Time `gorm:"column:last_seen_at"`
}

func (Session) TableName() string { return "sessions" }

// Invite es un link de invitación (D-09); solo se guarda el SHA-256 del token.
type Invite struct {
	TokenHash string     `gorm:"column:token_hash;primaryKey"`
	CreatedBy *int64     `gorm:"column:created_by"`
	ExpiresAt *time.Time `gorm:"column:expires_at"`
	MaxUses   int        `gorm:"column:max_uses"`
	Uses      int        `gorm:"column:uses"`
	CreatedAt time.Time  `gorm:"column:created_at"`
}

func (Invite) TableName() string { return "invites" }

// ReturnCode deja a un invitado volver a entrar como el mismo usuario; solo
// se guarda el SHA-256 del código.
type ReturnCode struct {
	CodeHash  string    `gorm:"column:code_hash;primaryKey"`
	UserID    int64     `gorm:"column:user_id"`
	CreatedAt time.Time `gorm:"column:created_at"`
}

func (ReturnCode) TableName() string { return "return_codes" }

// Setting es un par clave/valor de configuración guardada en la base.
type Setting struct {
	Key   string `gorm:"column:key;primaryKey"`
	Value string `gorm:"column:value"`
}

func (Setting) TableName() string { return "settings" }

// Open crea la carpeta de datos si hace falta, abre dataDir/boardgames.db y
// aplica las migraciones pendientes.
func Open(ctx context.Context, dataDir string) (*gorm.DB, error) {
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return nil, fmt.Errorf("carpeta de datos %s: %w", dataDir, err)
	}
	return OpenFile(ctx, filepath.Join(dataDir, FileName))
}

// OpenFile abre una base en path y migra.
func OpenFile(ctx context.Context, path string) (*gorm.DB, error) {
	g, err := openNoMigrate(path)
	if err != nil {
		return nil, err
	}
	if err := Migrate(ctx, g); err != nil {
		_ = Close(g)
		return nil, err
	}
	return g, nil
}

func openNoMigrate(path string) (*gorm.DB, error) {
	dsn := path + "?_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)"
	g, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{
		Logger:  logger.Discard,
		NowFunc: func() time.Time { return time.Now().UTC() },
	})
	if err != nil {
		return nil, fmt.Errorf("abrir la base %s: %w", path, err)
	}
	sqlDB, err := g.DB()
	if err != nil {
		return nil, err
	}
	sqlDB.SetMaxOpenConns(1) // SQLite: un escritor; también hace falta para el PRAGMA de las migraciones
	return g, nil
}

// ErrNewer: la base la migró un bgh más nuevo que este.
var ErrNewer = errors.New("la base es de una versión más nueva de bgh: actualizá bgh, o volvé atrás con `bgh update --rollback`")

// Migrate aplica las migraciones embebidas que falten. Si la base ya tiene
// migraciones que este binario no conoce, devuelve ErrNewer sin tocarla.
func Migrate(ctx context.Context, g *gorm.DB) error {
	p, err := provider(g)
	if err != nil {
		return err
	}
	have, err := p.GetDBVersion(ctx)
	if err != nil {
		return fmt.Errorf("migraciones: %w", err)
	}
	if src := p.ListSources(); len(src) > 0 && have > src[len(src)-1].Version {
		return ErrNewer
	}
	if _, err := p.Up(ctx); err != nil {
		return fmt.Errorf("migraciones: %w", err)
	}
	return nil
}

func migrateTo(ctx context.Context, g *gorm.DB, version int64) error {
	p, err := provider(g)
	if err != nil {
		return err
	}
	_, err = p.UpTo(ctx, version)
	return err
}

func provider(g *gorm.DB) (*goose.Provider, error) {
	sqlDB, err := g.DB()
	if err != nil {
		return nil, err
	}
	sub, err := fs.Sub(migrationsFS, "migrations")
	if err != nil {
		return nil, err
	}
	p, err := goose.NewProvider(goose.DialectSQLite3, sqlDB, sub)
	if err != nil {
		return nil, fmt.Errorf("migraciones: %w", err)
	}
	return p, nil
}

// Backup copia la base de dataDir a dst (que no tiene que existir) con VACUUM
// INTO: sale completa aunque haya datos en el WAL. No migra la original.
func Backup(ctx context.Context, dataDir, dst string) error {
	g, err := openNoMigrate(filepath.Join(dataDir, FileName))
	if err != nil {
		return err
	}
	defer Close(g)
	if err := g.WithContext(ctx).Exec("VACUUM INTO ?", dst).Error; err != nil {
		return fmt.Errorf("copiar la base: %w", err)
	}
	return nil
}

// HasActiveMatch dice si hay una partida en curso en la sala, sin migrar. Las
// que el admin dejó guardadas para otro día no cuentan.
func HasActiveMatch(ctx context.Context, dataDir string) (bool, error) {
	g, err := openNoMigrate(filepath.Join(dataDir, FileName))
	if err != nil {
		return false, err
	}
	defer Close(g)
	if !g.Migrator().HasTable("matches") {
		return false, nil
	}
	var n int64
	q := g.WithContext(ctx).Model(&Match{}).Where("phase = ?", MatchPlaying)
	if g.Migrator().HasColumn(&Match{}, "parked") {
		q = q.Where("parked = ?", false)
	}
	err = q.Count(&n).Error
	return n > 0, err
}

// Close cierra la conexión.
func Close(g *gorm.DB) error {
	sqlDB, err := g.DB()
	if err != nil {
		return err
	}
	return sqlDB.Close()
}

// Fases guardadas de una partida.
const (
	MatchPlaying = "playing"
	MatchOver    = "over"
	MatchAborted = "aborted"
)

// Match es una partida guardada.
type Match struct {
	ID          int64      `gorm:"column:id;primaryKey"`
	GameID      string     `gorm:"column:game_id"`
	GameVersion string     `gorm:"column:game_version"`
	Seed        string     `gorm:"column:seed"`
	RNGState    []byte     `gorm:"column:rng_state"`
	Players     string     `gorm:"column:players"`
	UserIDs     string     `gorm:"column:user_ids"`
	Options     string     `gorm:"column:options"`
	State       string     `gorm:"column:state"`
	Status      string     `gorm:"column:status"`
	Seq         int        `gorm:"column:seq"`
	Phase       string     `gorm:"column:phase"`
	CreatedAt   time.Time  `gorm:"column:created_at"`
	UpdatedAt   time.Time  `gorm:"column:updated_at"`
	FinishedAt  *time.Time `gorm:"column:finished_at"`
	// Parked: sin terminar, pero ya no está en la sala (el admin la dejó guardada).
	Parked bool `gorm:"column:parked"`
}

func (Match) TableName() string { return "matches" }

// MatchMove es una jugada aceptada.
type MatchMove struct {
	MatchID   int64     `gorm:"column:match_id;primaryKey"`
	Seq       int       `gorm:"column:seq;primaryKey"`
	PlayerID  string    `gorm:"column:player_id"`
	Move      string    `gorm:"column:move"`
	CreatedAt time.Time `gorm:"column:created_at"`
}

func (MatchMove) TableName() string { return "match_moves" }

// Game es un juego instalado.
type Game struct {
	ID            int64     `gorm:"column:id;primaryKey" json:"id"`
	Owner         string    `gorm:"column:owner" json:"owner"`
	Repo          string    `gorm:"column:repo" json:"repo"`
	Tag           string    `gorm:"column:tag" json:"tag"`
	Version       string    `gorm:"column:version" json:"version"`
	SHA256        string    `gorm:"column:sha256" json:"sha256"`
	Manifest      string    `gorm:"column:manifest" json:"-"`
	Path          string    `gorm:"column:path" json:"-"`
	InstalledAt   time.Time `gorm:"column:installed_at" json:"installedAt"`
	TrustedAuthor bool      `gorm:"column:trusted_author" json:"trustedAuthor"`
}

func (Game) TableName() string { return "games" }
