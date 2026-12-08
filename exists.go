package firebirddialect

import (
	"context"

	"github.com/uptrace/bun"
)

// Exists reports whether q matches a row. Use it instead of q.Exists: Bun's SELECT EXISTS and
// SELECT 1 WHERE EXISTS have no FROM clause, which Firebird requires.
func Exists(ctx context.Context, db bun.IDB, q *bun.SelectQuery) (bool, error) {
	var ok bool
	err := db.NewRaw("SELECT EXISTS (?) FROM rdb$database", q).Scan(ctx, &ok)
	return ok, err
}
