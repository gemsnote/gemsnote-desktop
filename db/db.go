package db

import (
	"database/sql"
	"embed"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/gemsnote/gemsnote/models"
	"github.com/gemsnote/gemsnote/utils"
	"github.com/sirupsen/logrus"

	_ "modernc.org/sqlite"
)

//go:embed migrations.sql
var migrationsFS embed.FS

type Database struct {
	db     *sql.DB
	dbPath string
	mu     sync.RWMutex

	currentUserID string
}

func New(dbPath string) (*Database, error) {
	if dbPath == "" {
		homeDir, _ := os.UserHomeDir()
		dbPath = filepath.Join(homeDir, ".gemsnote", "gemsnote.db")
	}

	dir := filepath.Dir(dbPath)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return nil, fmt.Errorf("failed to create db directory: %w", err)
	}

	// Apply connection-local pragmas through the DSN so every pooled SQLite
	// connection waits for a concurrent writer instead of immediately failing
	// with SQLITE_BUSY. WAL itself is enabled by migrations.sql and persists in
	// the database file.
	dsn := dbPath + "?_pragma=busy_timeout(10000)&_pragma=foreign_keys(1)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("failed to open database: %w", err)
	}

	database := &Database{
		db:     db,
		dbPath: dbPath,
	}

	if err := database.migrate(); err != nil {
		db.Close()
		return nil, fmt.Errorf("failed to migrate database: %w", err)
	}

	logrus.Info("Database initialized: ", dbPath)
	return database, nil
}

func NewInMemory() (*Database, error) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		return nil, err
	}
	// Each :memory: connection gets its own database, so the pool must be
	// capped at one connection or migrations and queries see different DBs.
	db.SetMaxOpenConns(1)

	database := &Database{
		db: db,
	}

	if err := database.migrate(); err != nil {
		db.Close()
		return nil, err
	}

	return database, nil
}

func (d *Database) Close() error {
	return d.db.Close()
}

const dbSchemaVersion = 7

func (d *Database) migrate() error {
	migrationSQL, err := migrationsFS.ReadFile("migrations.sql")
	if err != nil {
		return fmt.Errorf("failed to read migration file: %w", err)
	}

	if _, err = d.db.Exec(string(migrationSQL)); err != nil {
		return fmt.Errorf("failed to execute migration: %w", err)
	}

	var version int
	if err := d.db.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	if version < 1 {
		version = 1
	}

	steps := map[int]func(tx *sql.Tx) error{
		7: func(tx *sql.Tx) error {
			if err := d.ensureColumn(tx, "notes", "block_external_media", "INTEGER NOT NULL DEFAULT 0"); err != nil {
				return err
			}
			return d.ensureColumn(tx, "shared_notes", "block_external_media", "INTEGER NOT NULL DEFAULT 0")
		},
		5: func(tx *sql.Tx) error {
			if err := d.ensureColumn(tx, "users", "remote_user_id", "TEXT DEFAULT ''"); err != nil {
				return err
			}
			if _, err := tx.Exec(`UPDATE users SET remote_user_id = _id WHERE is_local = 0 AND COALESCE(remote_user_id, '') = ''`); err != nil {
				return err
			}
			if _, err := tx.Exec(`UPDATE users SET remote_user_id = '' WHERE remote_user_id IS NULL`); err != nil {
				return err
			}
			_, err := tx.Exec(`CREATE INDEX IF NOT EXISTS idx_users_remote_account ON users(remote_user_id, host)`)
			return err
		},
		4: func(tx *sql.Tx) error {
			if err := d.ensureColumn(tx, "note_histories", "is_markdown", "INTEGER"); err != nil {
				return err
			}
			if err := d.ensureColumn(tx, "note_histories", "attachments_json", "TEXT"); err != nil {
				return err
			}
			return d.ensureColumn(tx, "note_histories", "files_complete", "INTEGER NOT NULL DEFAULT 0")
		},
		3: func(tx *sql.Tx) error {
			if err := d.ensureColumn(tx, "notes", "local_edited_time", "INTEGER"); err != nil {
				return err
			}
			_, err := tx.Exec(`UPDATE notes SET local_edited_time = updated_time WHERE is_dirty = 1`)
			return err
		},
		2: func(tx *sql.Tx) error {
			for _, col := range []struct{ name, ddl string }{
				{"staging_snapshot_id", "TEXT DEFAULT ''"},
				{"staging_token", "TEXT DEFAULT ''"},
				{"staging_total", "INTEGER DEFAULT 0"},
				{"next_probe_at", "INTEGER DEFAULT 0"},
				{"pending_generation", "INTEGER DEFAULT 0"},
			} {
				if err := d.ensureColumn(tx, "shared_sync_state", col.name, col.ddl); err != nil {
					return err
				}
			}
			return nil
		},
	}

	for v := version + 1; v <= dbSchemaVersion; v++ {
		if v == 6 {
			if err := d.migrateOptionalTrashNotebook(); err != nil {
				return err
			}
			continue
		}
		tx, err := d.db.Begin()
		if err != nil {
			return err
		}
		if step, ok := steps[v]; ok {
			if err := step(tx); err != nil {
				tx.Rollback()
				return fmt.Errorf("migration step %d failed: %w", v, err)
			}
		}
		if _, err := tx.Exec(fmt.Sprintf("PRAGMA user_version = %d", v)); err != nil {
			tx.Rollback()
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
		logrus.Infof("Database schema migrated to version %d", v)
	}

	logrus.Info("Database migration completed")
	return nil
}

func (d *Database) ensureColumn(tx *sql.Tx, table, column, ddl string) error {
	rows, err := tx.Query(fmt.Sprintf("PRAGMA table_info(%s)", table))
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var cid int
		var name, ctype string
		var notNull, pk int
		var dfltValue any
		if err := rows.Scan(&cid, &name, &ctype, &notNull, &dfltValue, &pk); err != nil {
			return err
		}
		if name == column {
			return nil
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if _, err = tx.Exec(fmt.Sprintf("ALTER TABLE %s ADD COLUMN %s %s", table, column, ddl)); err != nil {
		return err
	}
	return nil
}

func (d *Database) SetCurrentUser(userID string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.currentUserID = userID
}

func (d *Database) GetCurrentUserID() string {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.currentUserID
}

func (d *Database) GetDBPath() string {
	return d.dbPath
}

// ResolveRemoteAccount gives one remote server account a stable local key.
// Legacy rows keep using the remote ID when it is unambiguous. If another
// server already uses that ID, a host-scoped key prevents either account from
// seeing or overwriting the other's cache.
func (d *Database) ResolveRemoteAccount(host, remoteUserID string) (string, *models.User, error) {
	host = NormalizeServerURL(host)
	users, err := d.GetAllUsers()
	if err != nil {
		return "", nil, err
	}
	for _, user := range users {
		if !user.IsLocal && user.ServerUserID() == remoteUserID && NormalizeServerURL(user.Host) == host {
			return user.ID, user, nil
		}
	}
	localID := remoteUserID
	if occupied, err := d.GetUser(localID); err != nil {
		return "", nil, err
	} else if occupied != nil {
		localID = SharedAccountID(host, remoteUserID)
		if scoped, err := d.GetUser(localID); err != nil {
			return "", nil, err
		} else if scoped != nil {
			return "", nil, fmt.Errorf("local account identity collision")
		}
	}
	return localID, nil, nil
}

func (d *Database) Begin() (*sql.Tx, error) {
	return d.db.Begin()
}

// ==================== User Operations ====================

func (d *Database) InsertUser(user *models.User) error {
	_, err := d.db.Exec(`
		INSERT OR REPLACE INTO users (
			_id, remote_user_id, username, email, pwd, token, host,
			last_sync_usn, last_sync_time, notebook_usn, note_usn, tag_usn,
			is_active, is_local, has_db, state, created_time, last_login_time
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`,
		user.ID, user.RemoteUserID, user.Username, user.Email, user.Pwd, user.Token, user.Host,
		user.LastSyncUsn, utils.TimeToUnix(user.LastSyncTime), user.NotebookUsn, user.NoteUsn, user.TagUsn,
		user.IsActive, user.IsLocal, user.HasDB, user.State, utils.TimeToUnix(user.CreatedTime), utils.TimeToUnix(user.LastLoginTime),
	)
	return err
}

func (d *Database) GetActiveUser() (*models.User, error) {
	row := d.db.QueryRow(`
		SELECT _id, remote_user_id, username, email, pwd, token, host,
			last_sync_usn, last_sync_time, notebook_usn, note_usn, tag_usn,
			is_active, is_local, has_db, state, created_time, last_login_time
		FROM users WHERE is_active = 1 LIMIT 1
	`)

	var user models.User
	var lastSyncTime, createdTime, lastLoginTime sql.NullInt64

	err := row.Scan(
		&user.ID, &user.RemoteUserID, &user.Username, &user.Email, &user.Pwd, &user.Token, &user.Host,
		&user.LastSyncUsn, &lastSyncTime, &user.NotebookUsn, &user.NoteUsn, &user.TagUsn,
		&user.IsActive, &user.IsLocal, &user.HasDB, &user.State, &createdTime, &lastLoginTime,
	)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}

	if lastSyncTime.Valid {
		t := utils.UnixToTime(lastSyncTime.Int64)
		user.LastSyncTime = &t
	}
	if createdTime.Valid {
		t := utils.UnixToTime(createdTime.Int64)
		user.CreatedTime = &t
	}
	if lastLoginTime.Valid {
		t := utils.UnixToTime(lastLoginTime.Int64)
		user.LastLoginTime = &t
	}

	return &user, nil
}

func (d *Database) UpdateUserToken(userID, token string) error {
	_, err := d.db.Exec(`UPDATE users SET token = ? WHERE _id = ?`, token, userID)
	return err
}

func (d *Database) UpdateLastSyncUsn(userID string, usn int64) error {
	_, err := d.db.Exec(`UPDATE users SET last_sync_usn = ? WHERE _id = ?`, usn, userID)
	return err
}

func (d *Database) GetAllLastSyncState(userID string) (lastUsn, notebookUsn, noteUsn, tagUsn int64, err error) {
	row := d.db.QueryRow(`
		SELECT last_sync_usn, notebook_usn, note_usn, tag_usn
		FROM users WHERE _id = ?
	`, userID)

	err = row.Scan(&lastUsn, &notebookUsn, &noteUsn, &tagUsn)
	return
}

func (d *Database) UpdateUserSyncState(userID string, state map[string]int64) error {
	var last, notebook, note, tag int64
	if err := d.db.QueryRow(`SELECT last_sync_usn, notebook_usn, note_usn, tag_usn FROM users WHERE _id = ?`, userID).Scan(&last, &notebook, &note, &tag); err != nil {
		return err
	}
	if value, ok := state["last_sync_usn"]; ok {
		last = value
	}
	if value, ok := state["notebook_usn"]; ok {
		notebook = value
	}
	if value, ok := state["note_usn"]; ok {
		note = value
	}
	if value, ok := state["tag_usn"]; ok {
		tag = value
	}
	lastSyncTime := time.Now().Unix()
	if value, ok := state["last_sync_time"]; ok {
		lastSyncTime = value
	}
	_, err := d.db.Exec(`
		UPDATE users SET 
			last_sync_usn = ?, 
			notebook_usn = ?, 
			note_usn = ?, 
			tag_usn = ?,
			last_sync_time = ?
		WHERE _id = ?
	`, last, notebook, note, tag, lastSyncTime, userID)
	return err
}

// HasPendingChanges reports whether the account has local data that must be
// uploaded before its login state can be safely cleared.
func (d *Database) HasPendingChanges(userID string) (bool, error) {
	var pending bool
	err := d.db.QueryRow(`
		SELECT EXISTS(
			SELECT 1 FROM notebooks WHERE user_id = ? AND is_dirty = 1
			UNION ALL
			SELECT 1 FROM notes WHERE user_id = ? AND is_dirty = 1
			UNION ALL
			SELECT 1 FROM tags WHERE user_id = ? AND is_dirty = 1
		)
	`, userID, userID, userID).Scan(&pending)
	return pending, err
}

// HasAccountCache reports whether personal or shared data is cached for an
// account. Even a partial download needs confirmation before being erased.
// A user/session row by itself is not cached content.
func (d *Database) HasAccountCache(userID string) (bool, error) {
	accountID := ""
	if user, err := d.GetUser(userID); err != nil {
		return false, err
	} else if user != nil && user.Host != "" {
		accountID = SharedAccountID(user.Host, user.ID)
	}
	var cached bool
	err := d.db.QueryRow(`
		SELECT EXISTS(
			SELECT 1 FROM notebooks WHERE user_id = ?
			UNION ALL
			SELECT 1 FROM notes WHERE user_id = ?
			UNION ALL
			SELECT 1 FROM tags WHERE user_id = ?
			UNION ALL
			SELECT 1 FROM images WHERE user_id = ?
			UNION ALL
			SELECT 1 FROM attachs WHERE user_id = ?
			UNION ALL
			SELECT 1 FROM shared_notes WHERE account_id = ?
			UNION ALL
			SELECT 1 FROM shared_notebooks WHERE account_id = ?
		)
	`, userID, userID, userID, userID, userID, accountID, accountID).Scan(&cached)
	return cached, err
}

func (d *Database) SetUserHasDB(userID string, hasDB bool) error {
	val := 0
	if hasDB {
		val = 1
	}
	_, err := d.db.Exec(`UPDATE users SET has_db = ? WHERE _id = ?`, val, userID)
	return err
}

func (d *Database) UpdateLastLoginTime(userID string) error {
	_, err := d.db.Exec(`UPDATE users SET last_login_time = ? WHERE _id = ?`, time.Now().Unix(), userID)
	return err
}

func (d *Database) GetUserByEmail(email string) (*models.User, error) {
	row := d.db.QueryRow(`
		SELECT _id, remote_user_id, username, email, pwd, token, host,
			last_sync_usn, last_sync_time, notebook_usn, note_usn, tag_usn,
			is_active, is_local, has_db, state, created_time, last_login_time
		FROM users WHERE email = ?
	`, email)

	var user models.User
	var lastSyncTime, createdTime, lastLoginTime sql.NullInt64

	err := row.Scan(
		&user.ID, &user.RemoteUserID, &user.Username, &user.Email, &user.Pwd, &user.Token, &user.Host,
		&user.LastSyncUsn, &lastSyncTime, &user.NotebookUsn, &user.NoteUsn, &user.TagUsn,
		&user.IsActive, &user.IsLocal, &user.HasDB, &user.State, &createdTime, &lastLoginTime,
	)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}

	if lastSyncTime.Valid {
		t := utils.UnixToTime(lastSyncTime.Int64)
		user.LastSyncTime = &t
	}
	if createdTime.Valid {
		t := utils.UnixToTime(createdTime.Int64)
		user.CreatedTime = &t
	}
	if lastLoginTime.Valid {
		t := utils.UnixToTime(lastLoginTime.Int64)
		user.LastLoginTime = &t
	}

	return &user, nil
}

func (d *Database) UpdateUserHost(userID, host string) error {
	_, err := d.db.Exec(`UPDATE users SET host = ? WHERE _id = ?`, host, userID)
	return err
}

func (d *Database) UpdateUserPwd(userID, pwd string) error {
	_, err := d.db.Exec(`UPDATE users SET pwd = ? WHERE _id = ?`, pwd, userID)
	return err
}

func (d *Database) GetUserByUsername(username string) (*models.User, error) {
	row := d.db.QueryRow(`
		SELECT _id, remote_user_id, username, email, pwd, token, host,
			last_sync_usn, last_sync_time, notebook_usn, note_usn, tag_usn,
			is_active, is_local, has_db, state, created_time, last_login_time
		FROM users WHERE username = ? AND is_local = 1
	`, username)

	var user models.User
	var lastSyncTime, createdTime, lastLoginTime sql.NullInt64

	err := row.Scan(
		&user.ID, &user.RemoteUserID, &user.Username, &user.Email, &user.Pwd, &user.Token, &user.Host,
		&user.LastSyncUsn, &lastSyncTime, &user.NotebookUsn, &user.NoteUsn, &user.TagUsn,
		&user.IsActive, &user.IsLocal, &user.HasDB, &user.State, &createdTime, &lastLoginTime,
	)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}

	if lastSyncTime.Valid {
		t := utils.UnixToTime(lastSyncTime.Int64)
		user.LastSyncTime = &t
	}
	if createdTime.Valid {
		t := utils.UnixToTime(createdTime.Int64)
		user.CreatedTime = &t
	}
	if lastLoginTime.Valid {
		t := utils.UnixToTime(lastLoginTime.Int64)
		user.LastLoginTime = &t
	}

	return &user, nil
}

func (d *Database) CountNotebooks(userID string) (int, error) {
	var count int
	err := d.db.QueryRow(`SELECT COUNT(*) FROM notebooks WHERE user_id = ? AND local_is_delete = 0`, userID).Scan(&count)
	return count, err
}

func (d *Database) CountAllNotes(userID string) (int, error) {
	var count int
	err := d.db.QueryRow(`SELECT COUNT(*) FROM notes WHERE user_id = ? AND is_trash = 0 AND (local_is_delete = 0 OR local_is_delete IS NULL)`, userID).Scan(&count)
	return count, err
}

func (d *Database) CountTags(userID string) (int, error) {
	var count int
	err := d.db.QueryRow(`SELECT COUNT(*) FROM tags WHERE user_id = ? AND local_is_delete = 0`, userID).Scan(&count)
	return count, err
}

// ==================== Missing Methods ====================

func (d *Database) UpdateUser(user *models.User) error {
	_, err := d.db.Exec(`
		UPDATE users SET remote_user_id = ?, username = ?, email = ?, token = ?, host = ?,
			is_active = ?, is_local = ?, last_sync_usn = ?
		WHERE _id = ?
	`, user.RemoteUserID, user.Username, user.Email, user.Token, user.Host, user.IsActive, user.IsLocal, user.LastSyncUsn, user.ID)
	return err
}

func (d *Database) MarkAllDataAsLocal(userID string) error {
	d.db.Exec(`UPDATE notes SET server_note_id = '', is_dirty = 1, local_is_new = 1 WHERE user_id = ?`, userID)
	d.db.Exec(`UPDATE notebooks SET server_notebook_id = '', is_dirty = 1, local_is_new = 1 WHERE user_id = ?`, userID)
	d.db.Exec(`UPDATE tags SET is_dirty = 1 WHERE user_id = ?`, userID)
	d.db.Exec(`UPDATE images SET server_file_id = '', is_dirty = 1 WHERE user_id = ?`, userID)
	d.db.Exec(`UPDATE attachs SET server_file_id = '', is_dirty = 1 WHERE user_id = ?`, userID)
	return nil
}

func (d *Database) DeleteAllNotes(userID string) error {
	_, err := d.db.Exec(`DELETE FROM notes WHERE user_id = ?`, userID)
	return err
}

func (d *Database) DeleteAllNotebooks(userID string) error {
	_, err := d.db.Exec(`DELETE FROM notebooks WHERE user_id = ?`, userID)
	return err
}

func (d *Database) DeleteAllTags(userID string) error {
	_, err := d.db.Exec(`DELETE FROM tags WHERE user_id = ?`, userID)
	return err
}

func (d *Database) DeleteAllImages(userID string) error {
	_, err := d.db.Exec(`DELETE FROM images WHERE user_id = ?`, userID)
	return err
}

func (d *Database) DeleteAllAttachs(userID string) error {
	_, err := d.db.Exec(`DELETE FROM attachs WHERE user_id = ?`, userID)
	return err
}

func (d *Database) DeleteAllNoteHistories(userID string) error {
	_, err := d.db.Exec(`DELETE FROM note_histories WHERE note_id IN (SELECT note_id FROM notes WHERE user_id = ?)`, userID)
	return err
}

func (d *Database) GetAllAttachs(userID string) ([]*models.Attach, error) {
	rows, err := d.db.Query(`
		SELECT _id, file_id, server_file_id, note_id, user_id, title, type, path, is_attach, is_dirty, created_time
		FROM attachs WHERE user_id = ?
	`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var attachs []*models.Attach
	for rows.Next() {
		var att models.Attach
		var createdTime sql.NullInt64
		err := rows.Scan(&att.ID, &att.FileID, &att.ServerFileID, &att.NoteID, &att.UserID,
			&att.Title, &att.Type, &att.Path, &att.IsAttach, &att.IsDirty, &createdTime)
		if err != nil {
			continue
		}
		if createdTime.Valid {
			t := utils.UnixToTime(createdTime.Int64)
			att.CreatedTime = &t
		}
		attachs = append(attachs, &att)
	}
	return attachs, nil
}

func (d *Database) GetAllImages(userID string) ([]*models.Image, error) {
	rows, err := d.db.Query(`
		SELECT _id, file_id, server_file_id, user_id, path, is_dirty, created_time
		FROM images WHERE user_id = ?
	`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var images []*models.Image
	for rows.Next() {
		var img models.Image
		var createdTime sql.NullInt64
		err := rows.Scan(&img.ID, &img.FileID, &img.ServerFileID, &img.UserID, &img.Path, &img.IsDirty, &createdTime)
		if err != nil {
			continue
		}
		if createdTime.Valid {
			t := utils.UnixToTime(createdTime.Int64)
			img.CreatedTime = &t
		}
		images = append(images, &img)
	}
	return images, nil
}
