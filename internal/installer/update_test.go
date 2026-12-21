package installer

import (
	"context"
	"os"
	"sync"
	"testing"
)

func TestCheckAndInstallUpdate(t *testing.T) {
	ctx := context.Background()
	f := newFake(t)
	f.releases["v1.9.0"], f.latest = goodZip(t, "1.9.0"), "v1.9.0"
	in := newInstaller(t, f)
	old, err := in.Install(ctx, "ana/contador", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	rows, _ := in.List(ctx)
	id := rows[0].ID
	if u, err := in.CheckUpdate(ctx, id); err != nil || u.Available || u.Current != "1.9.0" {
		t.Fatalf("al día: %+v %v", u, err)
	}
	// 1.10.0 es más nueva que 1.9.0 (no se compara como texto).
	f.releases["v1.10.0"], f.latest = goodZip(t, "1.10.0"), "v1.10.0"
	if u, err := in.CheckUpdate(ctx, id); err != nil || !u.Available || u.Latest != "v1.10.0" {
		t.Fatalf("hay nueva: %+v %v", u, err)
	}
	// La Sala y el panel la piden a la vez: se baja una sola vez.
	before := f.downloads.Load()
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			if _, err := in.InstallUpdate(ctx, id); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if n := f.downloads.Load() - before; n != 1 {
		t.Errorf("descargas: %d", n)
	}
	rows, _ = in.List(ctx)
	if len(rows) != 2 {
		t.Fatalf("tienen que quedar las dos versiones: %+v", rows)
	}
	if _, err := os.Stat(old.Dir); err != nil {
		t.Errorf("la versión vieja tiene que seguir: %v", err)
	}
	// Desde la fila vieja también se ve que ya está al día.
	if u, err := in.CheckUpdate(ctx, id); err != nil || u.Available || u.Current != "1.10.0" {
		t.Fatalf("después: %+v %v", u, err)
	}
	if _, err := in.CheckUpdate(ctx, 999); err == nil {
		t.Fatal("juego inexistente")
	}
}
