//go:build darwin

package analytics

/*
#cgo LDFLAGS: -lsqlite3
#include <sqlite3.h>
#include <stdlib.h>

static int op_sqlite_bind_text(sqlite3_stmt *stmt, int idx, const char *val, int n) {
	if (val == NULL || n == 0) {
		return sqlite3_bind_text(stmt, idx, "", 0, SQLITE_STATIC);
	}
	return sqlite3_bind_text(stmt, idx, val, n, SQLITE_TRANSIENT);
}
*/
import "C"

import (
	"errors"
	"fmt"
	"unsafe"
)

type sqliteDB struct {
	db *C.sqlite3
}

type sqliteStmt struct {
	db   *sqliteDB
	stmt *C.sqlite3_stmt
}

var (
	errSQLiteCorrupt = errors.New("sqlite database corrupt")
)

func openSQLite(path string, readOnly bool) (*sqliteDB, error) {
	cPath := C.CString(path)
	defer C.free(unsafe.Pointer(cPath))

	flags := C.int(C.SQLITE_OPEN_READWRITE | C.SQLITE_OPEN_CREATE | C.SQLITE_OPEN_FULLMUTEX)
	if readOnly {
		flags = C.int(C.SQLITE_OPEN_READONLY | C.SQLITE_OPEN_FULLMUTEX)
	}

	var raw *C.sqlite3
	rc := C.sqlite3_open_v2(cPath, &raw, flags, nil)
	if rc != C.SQLITE_OK {
		msg := sqliteErrString(raw, rc)
		if raw != nil {
			C.sqlite3_close_v2(raw)
		}
		if isCorruptCode(rc) {
			return nil, fmt.Errorf("%w: %s", errSQLiteCorrupt, msg)
		}
		return nil, fmt.Errorf("sqlite open %s: %s", path, msg)
	}
	C.sqlite3_busy_timeout(raw, 3000)
	return &sqliteDB{db: raw}, nil
}

func (d *sqliteDB) close() error {
	if d == nil || d.db == nil {
		return nil
	}
	rc := C.sqlite3_close_v2(d.db)
	d.db = nil
	if rc != C.SQLITE_OK {
		return fmt.Errorf("sqlite close failed (code %d)", int(rc))
	}
	return nil
}

func (d *sqliteDB) exec(sql string) error {
	if d == nil || d.db == nil {
		return errors.New("sqlite database closed")
	}
	cSQL := C.CString(sql)
	defer C.free(unsafe.Pointer(cSQL))

	var errMsg *C.char
	rc := C.sqlite3_exec(d.db, cSQL, nil, nil, &errMsg)
	if rc != C.SQLITE_OK {
		var msg string
		if errMsg != nil {
			msg = C.GoString(errMsg)
			C.sqlite3_free(unsafe.Pointer(errMsg))
		} else {
			msg = sqliteErrString(d.db, rc)
		}
		if isCorruptCode(rc) {
			return fmt.Errorf("%w: %s", errSQLiteCorrupt, msg)
		}
		return fmt.Errorf("sqlite exec: %s (code %d)", msg, int(rc))
	}
	return nil
}

func (d *sqliteDB) prepare(sql string) (*sqliteStmt, error) {
	if d == nil || d.db == nil {
		return nil, errors.New("sqlite database closed")
	}
	cSQL := C.CString(sql)
	defer C.free(unsafe.Pointer(cSQL))

	var raw *C.sqlite3_stmt
	rc := C.sqlite3_prepare_v2(d.db, cSQL, -1, &raw, nil)
	if rc != C.SQLITE_OK {
		msg := sqliteErrString(d.db, rc)
		if isCorruptCode(rc) {
			return nil, fmt.Errorf("%w: %s", errSQLiteCorrupt, msg)
		}
		return nil, fmt.Errorf("sqlite prepare: %s (code %d)", msg, int(rc))
	}
	return &sqliteStmt{db: d, stmt: raw}, nil
}

func (s *sqliteStmt) finalize() {
	if s == nil || s.stmt == nil {
		return
	}
	C.sqlite3_finalize(s.stmt)
	s.stmt = nil
}

func (s *sqliteStmt) reset() {
	if s == nil || s.stmt == nil {
		return
	}
	C.sqlite3_reset(s.stmt)
	C.sqlite3_clear_bindings(s.stmt)
}

func (s *sqliteStmt) bindInt64(idx int, v int64) error {
	rc := C.sqlite3_bind_int64(s.stmt, C.int(idx), C.sqlite3_int64(v))
	if rc != C.SQLITE_OK {
		return fmt.Errorf("sqlite bind int64(%d): %s", idx, sqliteErrString(s.db.db, rc))
	}
	return nil
}

func (s *sqliteStmt) bindText(idx int, v string) error {
	var rc C.int
	if len(v) == 0 {
		rc = C.op_sqlite_bind_text(s.stmt, C.int(idx), nil, 0)
	} else {
		cStr := C.CString(v)
		rc = C.op_sqlite_bind_text(s.stmt, C.int(idx), cStr, C.int(len(v)))
		C.free(unsafe.Pointer(cStr))
	}
	if rc != C.SQLITE_OK {
		return fmt.Errorf("sqlite bind text(%d): %s", idx, sqliteErrString(s.db.db, rc))
	}
	return nil
}

func (s *sqliteStmt) step() (bool, error) {
	rc := C.sqlite3_step(s.stmt)
	switch rc {
	case C.SQLITE_ROW:
		return true, nil
	case C.SQLITE_DONE:
		return false, nil
	default:
		msg := sqliteErrString(s.db.db, rc)
		if isCorruptCode(rc) {
			return false, fmt.Errorf("%w: %s", errSQLiteCorrupt, msg)
		}
		return false, fmt.Errorf("sqlite step: %s (code %d)", msg, int(rc))
	}
}

func (s *sqliteStmt) columnInt64(col int) int64 {
	return int64(C.sqlite3_column_int64(s.stmt, C.int(col)))
}

func (s *sqliteStmt) columnText(col int) string {
	ptr := C.sqlite3_column_text(s.stmt, C.int(col))
	if ptr == nil {
		return ""
	}
	n := C.sqlite3_column_bytes(s.stmt, C.int(col))
	if n <= 0 {
		return ""
	}
	return C.GoStringN((*C.char)(unsafe.Pointer(ptr)), n)
}

func isCorruptCode(rc C.int) bool {
	base := rc & 0xff
	return base == C.SQLITE_CORRUPT || base == C.SQLITE_NOTADB || base == C.SQLITE_FORMAT
}

func sqliteErrString(db *C.sqlite3, rc C.int) string {
	if db != nil {
		if msg := C.sqlite3_errmsg(db); msg != nil {
			return C.GoString(msg)
		}
	}
	if msg := C.sqlite3_errstr(rc); msg != nil {
		return C.GoString(msg)
	}
	return fmt.Sprintf("code %d", int(rc))
}
