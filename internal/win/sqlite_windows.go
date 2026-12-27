//go:build windows

package win

import (
	"errors"
	"fmt"
	"clipboard.local/router/internal/core"
	"path/filepath"
	"runtime"
	"sync"
	"unsafe"
)

var sqlite = SystemDLL("winsqlite3.dll")

type Database struct {
	mu       sync.Mutex
	handle   uintptr
	revision int64
}

func cString(s string) []byte { return append([]byte(s), 0) }
func (db *Database) sqlError(op string, code uintptr) error {
	return fmt.Errorf("SQLite %s failed (code %d); preserve the encrypted database", op, code)
}
func OpenDatabase(root string) (*Database, error) {
	if err := PrivateDir(root); err != nil {
		return nil, err
	}
	path := filepath.Join(root, "router.db")
	if err := NoReparse(path); err != nil {
		return nil, err
	}
	if err := sqlite.Load(); err != nil {
		return nil, fmt.Errorf("Windows SQLite is unavailable: %w", err)
	}
	db := &Database{}
	b := cString(path)
	r, _, _ := sqlite.NewProc("sqlite3_open_v2").Call(uintptr(unsafe.Pointer(&b[0])), uintptr(unsafe.Pointer(&db.handle)), 0x00000002|0x00000004|0x00010000, 0)
	runtime.KeepAlive(b)
	if r != 0 {
		if db.handle != 0 {
			db.Close()
		}
		return nil, db.sqlError("open", r)
	}
	if err := db.exec("PRAGMA journal_mode=WAL; PRAGMA synchronous=FULL; PRAGMA busy_timeout=2000; PRAGMA secure_delete=ON; PRAGMA trusted_schema=OFF; CREATE TABLE IF NOT EXISTS state(singleton INTEGER PRIMARY KEY CHECK(singleton=1), revision INTEGER NOT NULL, payload BLOB NOT NULL);"); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}
func (db *Database) exec(sql string) error {
	b := cString(sql)
	r, _, _ := sqlite.NewProc("sqlite3_exec").Call(db.handle, uintptr(unsafe.Pointer(&b[0])), 0, 0, 0)
	runtime.KeepAlive(b)
	if r != 0 {
		return db.sqlError("statement", r)
	}
	return nil
}
func (db *Database) prepare(sql string) (uintptr, error) {
	var stmt uintptr
	b := cString(sql)
	r, _, _ := sqlite.NewProc("sqlite3_prepare_v2").Call(db.handle, uintptr(unsafe.Pointer(&b[0])), uintptr(len(b)-1), uintptr(unsafe.Pointer(&stmt)), 0)
	runtime.KeepAlive(b)
	if r != 0 {
		return 0, db.sqlError("prepare", r)
	}
	return stmt, nil
}
func finalize(stmt uintptr) { sqlite.NewProc("sqlite3_finalize").Call(stmt) }
func (db *Database) read() (data []byte, revision int64, err error) {
	stmt, err := db.prepare("SELECT payload, revision FROM state WHERE singleton=1;")
	if err != nil {
		return nil, 0, err
	}
	defer finalize(stmt)
	r, _, _ := sqlite.NewProc("sqlite3_step").Call(stmt)
	if r == 101 {
		return nil, 0, nil
	}
	if r != 100 {
		return nil, 0, db.sqlError("read", r)
	}
	n, _, _ := sqlite.NewProc("sqlite3_column_bytes").Call(stmt, 0)
	if n == 0 || n > core.MaxStateBytes+65536 {
		return nil, 0, errors.New("Invalid encrypted SQLite payload size.")
	}
	p, _, _ := sqlite.NewProc("sqlite3_column_blob").Call(stmt, 0)
	if p == 0 {
		return nil, 0, errors.New("SQLite payload is null.")
	}
	data = append([]byte{}, unsafe.Slice((*byte)(unsafe.Pointer(p)), int(n))...)
	v, _, _ := sqlite.NewProc("sqlite3_column_int64").Call(stmt, 1)
	return data, int64(v), nil
}
func (db *Database) Load() ([]byte, error) {
	db.mu.Lock()
	defer db.mu.Unlock()
	if db.handle == 0 {
		return nil, errors.New("Database closed.")
	}
	b, rev, err := db.read()
	if err != nil {
		return nil, err
	}
	db.revision = rev
	if len(b) == 0 {
		return nil, nil
	}
	return Unprotect(b)
}
func (db *Database) Save(data []byte) error {
	encrypted, err := Protect(data)
	if err != nil {
		return err
	}
	db.mu.Lock()
	defer db.mu.Unlock()
	if db.handle == 0 {
		return errors.New("Database closed.")
	}
	if err = db.exec("BEGIN IMMEDIATE;"); err != nil {
		return err
	}
	committed := false
	defer func() {
		if !committed {
			_ = db.exec("ROLLBACK;")
		}
	}()
	_, rev, err := db.read()
	if err != nil {
		return err
	}
	if rev != db.revision {
		return errors.New("Another writer changed the database. Stop and restart this instance; no state was overwritten.")
	}
	stmt, err := db.prepare("INSERT INTO state(singleton,revision,payload) VALUES(1,?1,?2) ON CONFLICT(singleton) DO UPDATE SET revision=excluded.revision,payload=excluded.payload;")
	if err != nil {
		return err
	}
	defer finalize(stmt)
	r, _, _ := sqlite.NewProc("sqlite3_bind_int64").Call(stmt, 1, uintptr(rev+1))
	if r != 0 {
		return db.sqlError("bind revision", r)
	}
	r, _, _ = sqlite.NewProc("sqlite3_bind_blob").Call(stmt, 2, uintptr(unsafe.Pointer(&encrypted[0])), uintptr(len(encrypted)), ^uintptr(0))
	runtime.KeepAlive(encrypted)
	if r != 0 {
		return db.sqlError("bind payload", r)
	}
	r, _, _ = sqlite.NewProc("sqlite3_step").Call(stmt)
	if r != 101 {
		return db.sqlError("write", r)
	}
	if err = db.exec("COMMIT;"); err != nil {
		return err
	}
	committed = true
	db.revision = rev + 1
	return nil
}
func (db *Database) Integrity() error {
	db.mu.Lock()
	defer db.mu.Unlock()
	stmt, err := db.prepare("PRAGMA quick_check;")
	if err != nil {
		return err
	}
	defer finalize(stmt)
	r, _, _ := sqlite.NewProc("sqlite3_step").Call(stmt)
	if r != 100 {
		return db.sqlError("integrity", r)
	}
	p, _, _ := sqlite.NewProc("sqlite3_column_text").Call(stmt, 0)
	n, _, _ := sqlite.NewProc("sqlite3_column_bytes").Call(stmt, 0)
	if n != 2 || p == 0 || string(unsafe.Slice((*byte)(unsafe.Pointer(p)), int(n))) != "ok" {
		return errors.New("SQLite quick_check did not return ok.")
	}
	return nil
}
func (db *Database) Close() {
	db.mu.Lock()
	defer db.mu.Unlock()
	if db.handle != 0 {
		_ = db.exec("PRAGMA wal_checkpoint(TRUNCATE);")
		sqlite.NewProc("sqlite3_close_v2").Call(db.handle)
		db.handle = 0
	}
}
