package version

import (
	"strings"

	"golang.org/x/mod/semver"
)

// Compare compara dos versiones semver, con o sin "v" adelante. ok es false
// si alguna no es semver (p. ej. "dev").
func Compare(a, b string) (cmp int, ok bool) {
	a, b = "v"+strings.TrimPrefix(a, "v"), "v"+strings.TrimPrefix(b, "v")
	if !semver.IsValid(a) || !semver.IsValid(b) {
		return 0, false
	}
	return semver.Compare(a, b), true
}

// Newer dice si a es una versión posterior a b.
func Newer(a, b string) bool {
	c, ok := Compare(a, b)
	return ok && c > 0
}
