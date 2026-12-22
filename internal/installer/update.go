package installer

import (
	"context"
	"fmt"
	"net/url"

	"github.com/calli97/Boardgames-host/internal/db"
	"github.com/calli97/Boardgames-host/internal/version"
)

// Update es el resultado de buscar una versión nueva de un juego.
type Update struct {
	Current   string `json:"current"` // la versión instalada más nueva
	Latest    string `json:"latest"`  // tag del último release
	Available bool   `json:"available"`
}

// LatestTag devuelve el tag del último release de owner/repo.
func (in *Installer) LatestTag(ctx context.Context, owner, repo string) (string, error) {
	var rel release
	if err := in.apiGet(ctx, "/repos/"+url.PathEscape(owner)+"/"+url.PathEscape(repo)+"/releases/latest", &rel); err != nil {
		return "", err
	}
	if rel.TagName == "" {
		return "", ErrNoRelease
	}
	return rel.TagName, nil
}

func (in *Installer) checkUpdate(ctx context.Context, id int64) (*db.Game, *Update, error) {
	var row db.Game
	if err := in.DB.WithContext(ctx).First(&row, id).Error; err != nil {
		return nil, nil, err
	}
	var all []db.Game
	if err := in.DB.WithContext(ctx).Where("owner = ? AND repo = ?", row.Owner, row.Repo).Find(&all).Error; err != nil {
		return nil, nil, err
	}
	u := &Update{Current: row.Version}
	for _, g := range all {
		if version.Newer(g.Version, u.Current) {
			u.Current = g.Version
		}
	}
	tag, err := in.LatestTag(ctx, row.Owner, row.Repo)
	if err != nil {
		return nil, nil, err
	}
	u.Latest, u.Available = tag, version.Newer(tag, u.Current)
	return &row, u, nil
}

// CheckUpdate busca en GitHub si el juego id tiene un release más nuevo que
// todos los instalados.
func (in *Installer) CheckUpdate(ctx context.Context, id int64) (*Update, error) {
	_, u, err := in.checkUpdate(ctx, id)
	return u, err
}

// InstallUpdate instala el último release al lado de los que ya están. No
// toca las versiones viejas: las saca el servidor, que sabe si tienen partidas.
func (in *Installer) InstallUpdate(ctx context.Context, id int64) (*Update, error) {
	row, u, err := in.checkUpdate(ctx, id)
	if err != nil || !u.Available {
		return u, err
	}
	p, err := in.Install(ctx, row.Owner+"/"+row.Repo, u.Latest, nil)
	if err != nil {
		return nil, fmt.Errorf("no se pudo instalar %s: %w", u.Latest, err)
	}
	return &Update{Current: p.Manifest.Version, Latest: u.Latest}, nil
}
