// Package firebirddialect is a Bun dialect for Firebird 3 and newer databases in SQL dialect 3,
// tested on Firebird 3 and 5. Pair it with the github.com/nakagami/firebirdsql driver.
package firebirddialect

import (
	"database/sql"
	"log"
	"strconv"
	"strings"
	"time"
	"unsafe"

	"github.com/uptrace/bun/dialect"
	"github.com/uptrace/bun/dialect/feature"
	"github.com/uptrace/bun/schema"
)

// name is the dialect's Bun name: Bun has no Firebird constant and reads any value past its
// own as "custom".
const name dialect.Name = 64

// Firebird parses a UTF8 string literal of up to maxTextChars characters; longer values, and
// binary values past maxBinaryBytes, go out as a BLOB concatenation of literals.
const (
	maxTextChars   = 16383
	maxBinaryBytes = 32000
)

// Dialect is the Firebird dialect; New builds one.
type Dialect struct {
	schema.BaseDialect

	tables   *schema.Tables
	features feature.Feature
	version  int // server major version, 0 while unknown
}

var _ schema.Dialect = (*Dialect)(nil)

// Option configures New.
type Option func(d *Dialect)

// WithVersion fixes the server major version (3, 4, 5), so Init skips asking the server.
func WithVersion(major int) Option {
	return func(d *Dialect) { d.version = major }
}

// New is a dialect for bun.NewDB. Without WithVersion, bun.NewDB asks the server for its version
// through Init.
func New(opts ...Option) *Dialect {
	d := new(Dialect)
	d.tables = schema.NewTables(d)
	for _, opt := range opts {
		opt(d)
	}
	d.setFeatures()
	return d
}

// Init reads the server major version when WithVersion did not set it. An unreachable server
// keeps the Firebird 3 feature set, which every later version supports.
func (d *Dialect) Init(db *sql.DB) {
	if d.version != 0 {
		return
	}
	var v string
	if err := db.QueryRow("SELECT rdb$get_context('SYSTEM', 'ENGINE_VERSION') FROM rdb$database").Scan(&v); err != nil {
		log.Printf("firebirddialect: can't discover the Firebird version, using the Firebird 3 features: %s", err)
		return
	}
	major, _, _ := strings.Cut(v, ".")
	d.version, _ = strconv.Atoi(major)
	d.setFeatures()
}

// setFeatures is the feature set of d.version. Firebird 3 and 4 return one row from RETURNING
// on UPDATE and DELETE (a row of NULLs when none matched); Firebird 5 returns every row.
// Returning stays on for Firebird 3 anyway: without it Bun reads an inserted autoincrement key
// from LastInsertId, which Firebird does not have. Merge stays off: Bun writes MERGE without
// INTO and ends it with a semicolon, both syntax errors in Firebird.
func (d *Dialect) setFeatures() {
	d.features = feature.CTE |
		feature.Returning |
		feature.InsertReturning |
		feature.OffsetFetch |
		feature.UpdateTableAlias |
		feature.DeleteTableAlias |
		feature.FKDefaultOnAction
	if d.version >= 5 {
		d.features |= feature.DeleteReturning
	}
}

// Version is the server major version: WithVersion's, else what Init read, 0 when unknown.
func (d *Dialect) Version() int { return d.version }

func (d *Dialect) Name() dialect.Name { return name }

func (d *Dialect) Features() feature.Feature { return d.features }

func (d *Dialect) Tables() *schema.Tables { return d.tables }

func (d *Dialect) OnTable(table *schema.Table) {
	for _, field := range table.FieldMap {
		onField(field)
	}
}

func (d *Dialect) IdentQuote() byte { return '"' }

// AppendTime is a UTC TIMESTAMP literal; Firebird keeps 1/10000 of a second.
func (d *Dialect) AppendTime(b []byte, tm time.Time) []byte {
	b = append(b, "TIMESTAMP '"...)
	b = tm.UTC().AppendFormat(b, "2006-01-02 15:04:05.0000")
	return append(b, '\'')
}

func (d *Dialect) AppendString(b []byte, s string) []byte {
	return appendText(b, s)
}

// AppendJSON is the JSON text as a string literal: Firebird has no JSON type, JSON goes to
// BLOB SUB_TYPE TEXT columns.
func (d *Dialect) AppendJSON(b, jsonb []byte) []byte {
	return appendText(b, unsafe.String(unsafe.SliceData(jsonb), len(jsonb)))
}

// AppendBytes is an X'..' literal, a BLOB concatenation of them past maxBinaryBytes.
func (d *Dialect) AppendBytes(b, bs []byte) []byte {
	if bs == nil {
		return dialect.AppendNull(b)
	}
	if len(bs) <= maxBinaryBytes {
		return appendHex(b, bs)
	}
	b = append(b, "(CAST("...)
	b = appendHex(b, bs[:maxBinaryBytes])
	b = append(b, " AS BLOB SUB_TYPE BINARY)"...)
	for bs = bs[maxBinaryBytes:]; len(bs) > 0; {
		n := min(len(bs), maxBinaryBytes)
		b = append(b, " || "...)
		b = appendHex(b, bs[:n])
		bs = bs[n:]
	}
	return append(b, ')')
}

// AppendSequence is never called: OnTable writes the IDENTITY clause into the column type,
// because Firebird wants it before the NOT NULL that Bun appends ahead of the sequence.
func (d *Dialect) AppendSequence(b []byte, _ *schema.Table, _ *schema.Field) []byte {
	return b
}

func (d *Dialect) DefaultVarcharLen() int { return 255 }

// DefaultSchema is empty: Firebird 3 to 5 have no schemas.
func (d *Dialect) DefaultSchema() string { return "" }
