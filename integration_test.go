package firebirddialect

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"maps"
	"os"
	"strings"
	"testing"
	"time"

	_ "github.com/nakagami/firebirdsql"
	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect/feature"
)

// The servers come from compose.yml; a test skips the version whose URL is unset.
var servers = []struct{ name, env string }{
	{"firebird3", "FB3_URL"},
	{"firebird5", "FB5_URL"},
}

type space struct {
	bun.BaseModel `bun:"table:spaces"`
	ID            int64  `bun:",pk,autoincrement"`
	Name          string `bun:",notnull"`
}

type task struct {
	bun.BaseModel `bun:"table:tasks"`
	ID            int64  `bun:",pk,autoincrement"`
	SpaceID       int64  `bun:",notnull"`
	Space         *space `bun:"rel:belongs-to,join:space_id=id"`
	Title         string `bun:",notnull"`
	Done          bool   `bun:",notnull"`
	Due           time.Time
	DoneAt        *time.Time
	Score         float64
	Tags          map[string]string
	Data          []byte
	Notes         string `bun:",type:text"`
}

func eachServer(t *testing.T, fn func(t *testing.T, db *bun.DB, major int)) {
	for _, s := range servers {
		t.Run(s.name, func(t *testing.T) {
			url := os.Getenv(s.env)
			if url == "" {
				t.Skipf("%s is unset: docker compose up -d, then see README", s.env)
			}
			sqldb, err := sql.Open("firebirdsql", url)
			if err != nil {
				t.Fatal(err)
			}
			d := New()
			db := bun.NewDB(sqldb, d)
			t.Cleanup(func() { db.Close() })
			if d.Version() == 0 {
				t.Fatal("Init did not read the server version")
			}
			ctx := context.Background()
			for _, m := range []any{(*task)(nil), (*space)(nil)} {
				_, _ = db.NewDropTable().Model(m).Exec(ctx)
			}
			for _, m := range []any{(*space)(nil), (*task)(nil)} {
				if _, err := db.NewCreateTable().Model(m).Exec(ctx); err != nil {
					t.Fatal(err)
				}
			}
			fn(t, db, d.Version())
		})
	}
}

func TestRoundTrip(t *testing.T) {
	eachServer(t, func(t *testing.T, db *bun.DB, _ int) {
		ctx := context.Background()
		sp := &space{Name: "Home"}
		if _, err := db.NewInsert().Model(sp).Exec(ctx); err != nil {
			t.Fatal(err)
		}
		if sp.ID == 0 {
			t.Fatal("insert did not read back the identity key")
		}

		due := time.Date(2025, 6, 7, 8, 9, 10, 123456789, time.FixedZone("CEST", 2*3600))
		done := due.Add(time.Hour)
		in := &task{
			SpaceID: sp.ID,
			Title:   "it's a 'quoted' title",
			Done:    true,
			Due:     due,
			DoneAt:  &done,
			Score:   2.5,
			Tags:    map[string]string{"k": "v'1", "é": "ü"},
			Data:    bytes.Repeat([]byte{0, 1, 0xfe, 0xff}, 25000), // 100000 bytes, past one binary literal
			Notes:   strings.Repeat("dž'ab", 10000),                // 50000 characters, past one text literal
		}
		if _, err := db.NewInsert().Model(in).Exec(ctx); err != nil {
			t.Fatal(err)
		}

		out := new(task)
		if err := db.NewSelect().Model(out).Relation("Space").Where(`?TableAlias."id" = ?`, in.ID).Scan(ctx); err != nil {
			t.Fatal(err)
		}
		if out.Title != in.Title || !out.Done || out.Score != in.Score || out.Notes != in.Notes {
			t.Errorf("scalars differ: %q %v %v, notes equal %v", out.Title, out.Done, out.Score, out.Notes == in.Notes)
		}
		if !bytes.Equal(out.Data, in.Data) {
			t.Errorf("data: %d bytes back, %d in", len(out.Data), len(in.Data))
		}
		if !maps.Equal(out.Tags, in.Tags) {
			t.Errorf("tags: %v", out.Tags)
		}
		// Firebird keeps 1/10000 of a second
		if want := due.Truncate(100 * time.Microsecond); !out.Due.Equal(want) || out.Due.Location() != time.UTC {
			t.Errorf("due: %v, want %v in UTC", out.Due, want)
		}
		if out.DoneAt == nil || !out.DoneAt.Equal(done.Truncate(100*time.Microsecond)) {
			t.Errorf("done_at: %v", out.DoneAt)
		}
		if out.Space == nil || out.Space.Name != "Home" {
			t.Errorf("space relation: %+v", out.Space)
		}
	})
}

func TestQueries(t *testing.T) {
	eachServer(t, func(t *testing.T, db *bun.DB, major int) {
		ctx := context.Background()
		sp := &space{Name: "Work"}
		if _, err := db.NewInsert().Model(sp).Exec(ctx); err != nil {
			t.Fatal(err)
		}
		for _, title := range []string{"a", "b", "c", "d"} {
			if _, err := db.NewInsert().Model(&task{SpaceID: sp.ID, Title: title}).Exec(ctx); err != nil {
				t.Fatal(err)
			}
		}

		var titles []string
		if err := db.NewSelect().Model((*task)(nil)).Column("title").Order("title").Limit(2).Offset(1).Scan(ctx, &titles); err != nil {
			t.Fatal(err)
		}
		if strings.Join(titles, ",") != "b,c" {
			t.Errorf("limit/offset: %v", titles)
		}

		n, err := db.NewSelect().Model((*task)(nil)).Where(`"title" > ?`, "a").Count(ctx)
		if err != nil || n != 3 {
			t.Errorf("count: %d, %v", n, err)
		}

		var tasks []task
		total, err := db.NewSelect().Model(&tasks).Order("title").Limit(1).ScanAndCount(ctx)
		if err != nil || total != 4 || len(tasks) != 1 || tasks[0].Title != "a" {
			t.Errorf("scan and count: %d %v, %v", total, tasks, err)
		}

		for _, c := range []struct {
			title string
			want  bool
		}{{"c", true}, {"z", false}} {
			ok, err := Exists(ctx, db, db.NewSelect().Model((*task)(nil)).Where(`"title" = ?`, c.title))
			if err != nil || ok != c.want {
				t.Errorf("exists %q: %v, %v", c.title, ok, err)
			}
		}

		var renamed string
		if _, err := db.NewUpdate().Model((*task)(nil)).Set(`"title" = ?`, "C").Where(`"title" = ?`, "c").Returning(`"title"`).Exec(ctx, &renamed); err != nil || renamed != "C" {
			t.Errorf("update returning: %q, %v", renamed, err)
		}

		del := func() *bun.DeleteQuery {
			return db.NewDelete().Model((*task)(nil)).Where(`"title" IN (?)`, bun.List([]string{"a", "b"}))
		}
		if major >= 5 {
			var gone []string
			if _, err := del().Returning(`"title"`).Exec(ctx, &gone); err != nil || len(gone) != 2 {
				t.Errorf("delete returning: %v, %v", gone, err)
			}
		} else {
			var unsupported *feature.NotSupportError
			if _, err := del().Returning(`"title"`).Exec(ctx); !errors.As(err, &unsupported) {
				t.Errorf("delete returning on Firebird %d: %v, want not supported", major, err)
			}
			if res, err := del().Exec(ctx); err != nil {
				t.Error(err)
			} else if n, _ := res.RowsAffected(); n != 2 {
				t.Errorf("deleted %d rows", n)
			}
		}
	})
}

// A nested RunInTx is a savepoint: its rollback keeps the outer transaction's rows.
func TestSavepoint(t *testing.T) {
	eachServer(t, func(t *testing.T, db *bun.DB, _ int) {
		ctx := context.Background()
		errInner := errors.New("inner")
		err := db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
			if _, err := tx.NewInsert().Model(&space{Name: "outer"}).Exec(ctx); err != nil {
				return err
			}
			err := tx.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
				if _, err := tx.NewInsert().Model(&space{Name: "inner"}).Exec(ctx); err != nil {
					return err
				}
				return errInner
			})
			if !errors.Is(err, errInner) {
				return err
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		if err := db.NewSelect().Model((*space)(nil)).Column("name").Scan(ctx, &names); err != nil {
			t.Fatal(err)
		}
		if strings.Join(names, ",") != "outer" {
			t.Errorf("spaces: %v", names)
		}
	})
}
