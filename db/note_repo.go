package db

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"github.com/gemsnote/gemsnote/models"
	"github.com/gemsnote/gemsnote/utils"
)

func initialLocalEditTime(note *models.Note) interface{} {
	if note.LocalEditedTime != nil {
		return noteTime(note.LocalEditedTime)
	}
	if note.IsDirty {
		return noteTime(note.UpdatedTime)
	}
	return nil
}

func (d *Database) InsertNote(note *models.Note) error {
	tagsJSON, _ := json.Marshal(note.Tags)

	_, err := d.db.Exec(`
		INSERT OR REPLACE INTO notes (
			_id, note_id, server_note_id, notebook_id, user_id,
			title, content, desc, abstract, img_src, tags,
			is_markdown, is_trash, is_blog, is_star, usn,
			is_dirty, content_is_dirty, local_is_new, local_is_delete, init_sync,
			conflict_note_id, conflict_time, conflict_fixed, err,
			created_time, updated_time, local_edited_time, block_external_media
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, (? OR COALESCE((SELECT block_external_media FROM notes WHERE note_id=? AND user_id=?),0)))
	`,
		note.ID, note.NoteID, note.ServerNoteID, notebookValue(note.NotebookID, note.IsTrash), note.UserID,
		note.Title, note.Content, note.Desc, note.Abstract, note.ImgSrc, string(tagsJSON),
		note.IsMarkdown, note.IsTrash, note.IsBlog, note.IsStar, note.Usn,
		note.IsDirty, note.ContentIsDirty, note.LocalIsNew, note.LocalIsDelete, note.InitSync,
		note.ConflictNoteID, utils.TimeToUnix(note.ConflictTime), note.ConflictFixed, note.Err,
		utils.TimeToUnix(note.CreatedTime), utils.TimeToUnix(note.UpdatedTime), initialLocalEditTime(note), note.BlockExternalMedia, note.NoteID, note.UserID,
	)
	return err
}

func (d *Database) InsertNoteTx(tx *sql.Tx, note *models.Note) error {
	tagsJSON, _ := json.Marshal(note.Tags)

	_, err := tx.Exec(`
		INSERT OR REPLACE INTO notes (
			_id, note_id, server_note_id, notebook_id, user_id,
			title, content, desc, abstract, img_src, tags,
			is_markdown, is_trash, is_blog, is_star, usn,
			is_dirty, content_is_dirty, local_is_new, local_is_delete, init_sync,
			conflict_note_id, conflict_time, conflict_fixed, err,
			created_time, updated_time, local_edited_time, block_external_media
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, (? OR COALESCE((SELECT block_external_media FROM notes WHERE note_id=? AND user_id=?),0)))
	`,
		note.ID, note.NoteID, note.ServerNoteID, notebookValue(note.NotebookID, note.IsTrash), note.UserID,
		note.Title, note.Content, note.Desc, note.Abstract, note.ImgSrc, string(tagsJSON),
		note.IsMarkdown, note.IsTrash, note.IsBlog, note.IsStar, note.Usn,
		note.IsDirty, note.ContentIsDirty, note.LocalIsNew, note.LocalIsDelete, note.InitSync,
		note.ConflictNoteID, utils.TimeToUnix(note.ConflictTime), note.ConflictFixed, note.Err,
		utils.TimeToUnix(note.CreatedTime), utils.TimeToUnix(note.UpdatedTime), initialLocalEditTime(note), note.BlockExternalMedia, note.NoteID, note.UserID,
	)
	return err
}

func (d *Database) GetNote(noteID string) (*models.Note, error) {
	row := d.db.QueryRow(`
		SELECT _id, note_id, server_note_id, notebook_id, user_id,
			title, content, desc, abstract, img_src, tags,
			is_markdown, is_trash, is_blog, is_star, usn,
			is_dirty, content_is_dirty, local_is_new, local_is_delete, init_sync,
			conflict_note_id, conflict_time, conflict_fixed, err,
			created_time, updated_time, local_edited_time, block_external_media
		FROM notes WHERE note_id = ?
	`, noteID)

	return d.scanNote(row)
}

func (d *Database) GetNoteByServerID(serverNoteID string) (*models.Note, error) {
	query := `
		SELECT _id, note_id, server_note_id, notebook_id, user_id,
			title, content, desc, abstract, img_src, tags,
			is_markdown, is_trash, is_blog, is_star, usn,
			is_dirty, content_is_dirty, local_is_new, local_is_delete, init_sync,
			conflict_note_id, conflict_time, conflict_fixed, err,
			created_time, updated_time, local_edited_time, block_external_media
		FROM notes WHERE server_note_id = ?`
	args := []any{serverNoteID}
	if userID := d.GetCurrentUserID(); userID != "" {
		query += ` AND user_id = ?`
		args = append(args, userID)
	}
	row := d.db.QueryRow(query, args...)

	return d.scanNote(row)
}

func (d *Database) SetServerNoteID(noteID, serverNoteID string) error {
	_, err := d.db.Exec(`UPDATE notes SET server_note_id = ? WHERE note_id = ?`, serverNoteID, noteID)
	return err
}

func (d *Database) GetLocalNoteID(serverNoteID string) (string, error) {
	query, args := `SELECT note_id FROM notes WHERE server_note_id = ?`, []any{serverNoteID}
	if userID := d.GetCurrentUserID(); userID != "" {
		query += ` AND user_id = ?`
		args = append(args, userID)
	}
	row := d.db.QueryRow(query, args...)
	var noteID string
	err := row.Scan(&noteID)
	if err == sql.ErrNoRows {
		return "", nil
	}
	return noteID, err
}

func (d *Database) GetServerNoteID(noteID string) (string, error) {
	row := d.db.QueryRow(`SELECT server_note_id FROM notes WHERE note_id = ?`, noteID)
	var serverID string
	err := row.Scan(&serverID)
	if err == sql.ErrNoRows {
		return "", nil
	}
	return serverID, err
}

func (d *Database) GetNotes(notebookID string) ([]*models.Note, error) {
	rows, err := d.db.Query(`
		SELECT _id, note_id, server_note_id, notebook_id, user_id,
			title, content, desc, abstract, img_src, tags,
			is_markdown, is_trash, is_blog, is_star, usn,
			is_dirty, content_is_dirty, local_is_new, local_is_delete, init_sync,
			conflict_note_id, conflict_time, conflict_fixed, err,
			created_time, updated_time, local_edited_time, block_external_media
		FROM notes 
		WHERE notebook_id = ? AND is_trash = 0 AND (local_is_delete = 0 OR local_is_delete IS NULL)
		ORDER BY COALESCE(CASE WHEN is_dirty = 1 THEN local_edited_time END, updated_time) DESC
	`, notebookID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	return d.scanNotes(rows)
}

func (d *Database) GetTrashNotes(userID string) ([]*models.Note, error) {
	rows, err := d.db.Query(`
		SELECT _id, note_id, server_note_id, notebook_id, user_id,
			title, content, desc, abstract, img_src, tags,
			is_markdown, is_trash, is_blog, is_star, usn,
			is_dirty, content_is_dirty, local_is_new, local_is_delete, init_sync,
			conflict_note_id, conflict_time, conflict_fixed, err,
			created_time, updated_time, local_edited_time, block_external_media
		FROM notes 
		WHERE user_id = ? AND is_trash = 1 AND (local_is_delete = 0 OR local_is_delete IS NULL)
		ORDER BY COALESCE(CASE WHEN is_dirty = 1 THEN local_edited_time END, updated_time) DESC
	`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	return d.scanNotes(rows)
}

func (d *Database) GetAllNotes(userID string) ([]*models.Note, error) {
	rows, err := d.db.Query(`
		SELECT _id, note_id, server_note_id, notebook_id, user_id,
			title, content, desc, abstract, img_src, tags,
			is_markdown, is_trash, is_blog, is_star, usn,
			is_dirty, content_is_dirty, local_is_new, local_is_delete, init_sync,
			conflict_note_id, conflict_time, conflict_fixed, err,
			created_time, updated_time, local_edited_time, block_external_media
		FROM notes
		WHERE user_id = ? AND is_trash = 0 AND (local_is_delete = 0 OR local_is_delete IS NULL)
		ORDER BY COALESCE(CASE WHEN is_dirty = 1 THEN local_edited_time END, updated_time) DESC
	`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	return d.scanNotes(rows)
}

func (d *Database) MarkNoteLocalDelete(noteID string) error {
	_, err := d.db.Exec(`
		UPDATE notes SET local_is_delete = 1, is_dirty = 1, is_trash = 1, local_edited_time = ?
		WHERE note_id = ?
	`, time.Now().Unix(), noteID)
	return err
}

func (d *Database) GetStarNotes(userID string) ([]*models.Note, error) {
	rows, err := d.db.Query(`
		SELECT _id, note_id, server_note_id, notebook_id, user_id,
			title, content, desc, abstract, img_src, tags,
			is_markdown, is_trash, is_blog, is_star, usn,
			is_dirty, content_is_dirty, local_is_new, local_is_delete, init_sync,
			conflict_note_id, conflict_time, conflict_fixed, err,
			created_time, updated_time, local_edited_time, block_external_media
		FROM notes
		WHERE user_id = ? AND is_star = 1 AND is_trash = 0 AND (local_is_delete = 0 OR local_is_delete IS NULL)
		ORDER BY COALESCE(CASE WHEN is_dirty = 1 THEN local_edited_time END, updated_time) DESC
	`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	return d.scanNotes(rows)
}

func (d *Database) SearchNotes(userID, keyword string) ([]*models.Note, error) {
	rows, err := d.db.Query(`
		SELECT _id, note_id, server_note_id, notebook_id, user_id,
			title, content, desc, abstract, img_src, tags,
			is_markdown, is_trash, is_blog, is_star, usn,
			is_dirty, content_is_dirty, local_is_new, local_is_delete, init_sync,
			conflict_note_id, conflict_time, conflict_fixed, err,
			created_time, updated_time, local_edited_time, block_external_media
		FROM notes 
		WHERE user_id = ? AND is_trash = 0 AND (local_is_delete = 0 OR local_is_delete IS NULL)
			AND (title LIKE ? OR content LIKE ?)
		ORDER BY COALESCE(CASE WHEN is_dirty = 1 THEN local_edited_time END, updated_time) DESC
	`, userID, "%"+keyword+"%", "%"+keyword+"%")
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	return d.scanNotes(rows)
}

func (d *Database) SearchNotesByTag(userID, tag string) ([]*models.Note, error) {
	rows, err := d.db.Query(`
		SELECT _id, note_id, server_note_id, notebook_id, user_id,
			title, content, desc, abstract, img_src, tags,
			is_markdown, is_trash, is_blog, is_star, usn,
			is_dirty, content_is_dirty, local_is_new, local_is_delete, init_sync,
			conflict_note_id, conflict_time, conflict_fixed, err,
			created_time, updated_time, local_edited_time, block_external_media
		FROM notes 
		WHERE user_id = ? AND is_trash = 0 AND (local_is_delete = 0 OR local_is_delete IS NULL)
			AND tags LIKE ?
		ORDER BY COALESCE(CASE WHEN is_dirty = 1 THEN local_edited_time END, updated_time) DESC
	`, userID, "%\""+tag+"\"%")
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	return d.scanNotes(rows)
}

func (d *Database) GetDirtyNotes(userID string) ([]*models.Note, error) {
	rows, err := d.db.Query(`
		SELECT _id, note_id, server_note_id, notebook_id, user_id,
			title, content, desc, abstract, img_src, tags,
			is_markdown, is_trash, is_blog, is_star, usn,
			is_dirty, content_is_dirty, local_is_new, local_is_delete, init_sync,
			conflict_note_id, conflict_time, conflict_fixed, err,
			created_time, updated_time, local_edited_time, block_external_media
		FROM notes WHERE user_id = ? AND is_dirty = 1
	`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	return d.scanNotes(rows)
}

// RequeueMissingDesktopNotes queues clean local notes absent from the current
// server snapshot for verification by updateNote. It deliberately preserves
// the known server ID: a partial/interrupted snapshot is not proof that the
// remote object was deleted. The push path only creates a replacement after
// the server explicitly reports that the ID does not exist.
func (d *Database) RequeueMissingDesktopNotes(userID string, remoteIDs map[string]bool) error {
	rows, err := d.db.Query(`
		SELECT note_id, server_note_id FROM notes
		WHERE user_id = ? AND is_dirty = 0 AND is_trash = 0
	`, userID)
	if err != nil {
		return err
	}
	var missing, relink []string
	for rows.Next() {
		var localID, remoteID string
		if err := rows.Scan(&localID, &remoteID); err != nil {
			rows.Close()
			return err
		}
		if remoteID == "" && remoteIDs[localID] {
			relink = append(relink, localID)
		} else if !remoteIDs[remoteID] {
			missing = append(missing, localID)
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	for _, localID := range relink {
		if _, err := d.db.Exec(`UPDATE notes SET server_note_id = ?, local_is_delete = 0 WHERE user_id = ? AND note_id = ?`, localID, userID, localID); err != nil {
			return err
		}
	}
	for _, localID := range missing {
		if _, err := d.db.Exec(`UPDATE notes SET is_dirty = 1, local_is_new = 0, local_is_delete = 0 WHERE note_id = ? AND user_id = ?`, localID, userID); err != nil {
			return err
		}
	}
	for remoteID := range remoteIDs {
		if _, err := d.db.Exec(`UPDATE notes SET local_is_delete = 0 WHERE user_id = ? AND server_note_id = ? AND is_dirty = 0 AND is_trash = 0`, userID, remoteID); err != nil {
			return err
		}
	}
	return nil
}

// RestoreLostServerNoteMappings repairs mappings cleared by older full-sync
// reconciliation. A positive USN proves the row has previously existed on a
// server; genuinely new local notes have USN zero and are intentionally left
// untouched.
func (d *Database) RestoreLostServerNoteMappings(userID string) error {
	_, err := d.db.Exec(`
		UPDATE notes
		SET server_note_id = note_id, local_is_new = 0
		WHERE user_id = ? AND server_note_id = '' AND local_is_new = 1 AND usn > 0
	`, userID)
	return err
}

func (d *Database) UpdateNote(note *models.Note) error {
	tagsJSON, _ := json.Marshal(note.Tags)

	_, err := d.db.Exec(`
		UPDATE notes SET
			title = ?, content = ?, desc = ?, tags = ?, is_markdown = ?,
			is_dirty = ?, content_is_dirty = ?, local_edited_time = ?, block_external_media=block_external_media OR ?
		WHERE note_id = ?
	`, note.Title, note.Content, note.Desc, string(tagsJSON), note.IsMarkdown, note.IsDirty, note.ContentIsDirty, time.Now().Unix(), note.BlockExternalMedia, note.NoteID)
	return err
}

func (d *Database) SetNoteNotebook(noteID, notebookID string) error {
	_, err := d.db.Exec(`UPDATE notes SET notebook_id = ? WHERE note_id = ?`, notebookID, noteID)
	return err
}

// ApplyRemoteNote atomically confirms the downloaded body and metadata. A
// concurrent local edit must not be cleared by an in-flight network response.
func (d *Database) ApplyRemoteNote(before, remote *models.Note) error {
	tags, _ := json.Marshal(remote.Tags)
	beforeTags, _ := json.Marshal(before.Tags)
	result, err := d.db.Exec(`UPDATE notes SET
		content = ?, notebook_id = ?, title = ?, desc = ?, abstract = ?, img_src = ?, tags = ?,
		is_markdown = ?, is_trash = ?, is_blog = ?, is_star = ?, usn = ?,
		updated_time = COALESCE(?, updated_time), created_time = COALESCE(?, created_time),
		init_sync = 0, err = '', is_dirty = 0, content_is_dirty = 0, local_is_new = 0, local_is_delete = 0, block_external_media=block_external_media OR ?
		WHERE note_id = ? AND user_id = ? AND usn = ? AND is_dirty = ? AND content = ?
		AND title = ? AND tags = ? AND COALESCE(notebook_id, '') = ? AND is_star = ? AND is_trash = ? AND local_is_delete = ?`,
		remote.Content, notebookValue(remote.NotebookID, remote.IsTrash), remote.Title, remote.Desc, remote.Abstract, remote.ImgSrc, string(tags),
		remote.IsMarkdown, remote.IsTrash, remote.IsBlog, remote.IsStar, remote.Usn,
		noteTime(remote.UpdatedTime), noteTime(remote.CreatedTime), remote.BlockExternalMedia, before.NoteID, before.UserID, before.Usn, before.IsDirty, before.Content,
		before.Title, string(beforeTags), before.NotebookID, before.IsStar, before.IsTrash, before.LocalIsDelete)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return fmt.Errorf("note changed locally during download: %s", before.NoteID)
	}
	return nil
}

func noteTime(t *time.Time) interface{} {
	if t == nil || t.IsZero() {
		return nil
	}
	return t.Unix()
}

func (d *Database) UpdateNoteForce(note *models.Note, needReloadContent bool) error {
	tagsJSON, _ := json.Marshal(note.Tags)
	notebookID := note.NotebookID
	if notebookID == "" && !note.IsTrash {
		// Metadata-only server responses may omit NotebookId. Preserve the
		// existing local relationship instead of violating the FK constraint.
		if existing, _ := d.GetNote(note.NoteID); existing != nil {
			notebookID = existing.NotebookID
		}
	}

	initSync := note.InitSync
	if !needReloadContent {
		initSync = false
	}

	_, err := d.db.Exec(`
		UPDATE notes SET
			notebook_id = ?, title = ?, desc = ?, abstract = ?, img_src = ?, tags = ?,
			is_markdown = ?, is_trash = ?, is_blog = ?, is_star = ?, usn = ?,
			is_dirty = 0, content_is_dirty = 0, local_is_new = 0, local_is_delete = 0, init_sync = ?,
			err = '', updated_time = COALESCE(?, updated_time), block_external_media=block_external_media OR ?
		WHERE note_id = ?
	`, notebookValue(notebookID, note.IsTrash), note.Title, note.Desc, note.Abstract, note.ImgSrc, string(tagsJSON),
		note.IsMarkdown, note.IsTrash, note.IsBlog, note.IsStar, note.Usn, initSync, noteTime(note.UpdatedTime), note.BlockExternalMedia, note.NoteID)
	return err
}

func (d *Database) AddNoteForce(note *models.Note) (*models.Note, error) {
	note.ID = utils.ObjectId()
	if note.NoteID == "" {
		note.NoteID = note.ID
	}
	if note.ServerNoteID == "" && note.NoteID != "" {
		note.ServerNoteID = note.NoteID
	}
	if existing, err := d.GetNote(note.NoteID); err != nil {
		return nil, err
	} else if existing != nil && existing.UserID != note.UserID {
		note.NoteID = utils.ObjectId()
	}

	localNotebookID, _ := d.GetNotebookIDByServerID(note.NotebookID)
	if localNotebookID != "" {
		note.NotebookID = localNotebookID
	}

	note.IsDirty = false
	note.LocalIsNew = false
	note.LocalIsDelete = false
	// A snapshot already includes its body (including a valid empty body).
	// Persist it once rather than rewriting large content in a second commit.
	note.InitSync = !note.ContentPresent

	err := d.InsertNote(note)
	if err != nil {
		return nil, err
	}
	return note, nil
}

func (d *Database) DeleteNote(noteID string) error {
	_, err := d.db.Exec(`
		UPDATE notes SET is_trash = 1, is_dirty = 1, local_edited_time = ?
		WHERE note_id = ?
	`, time.Now().Unix(), noteID)
	return err
}

func (d *Database) DeleteNoteForce(noteID string) error {
	tx, err := d.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	query, args := `SELECT COUNT(*) FROM notes WHERE note_id=?`, []any{noteID}
	if userID := d.GetCurrentUserID(); userID != "" {
		query += ` AND user_id=?`
		args = append(args, userID)
	}
	var found int
	if err = tx.QueryRow(query, args...).Scan(&found); err != nil {
		return err
	}
	if found == 0 {
		return nil
	}
	for _, q := range []string{`DELETE FROM note_histories WHERE note_id=?`, `DELETE FROM attachs WHERE note_id=?`, `DELETE FROM notes WHERE note_id=?`} {
		if _, err = tx.Exec(q, noteID); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (d *Database) DeleteLocalNote(noteID string) error {
	_, err := d.db.Exec(`DELETE FROM notes WHERE note_id = ?`, noteID)
	return err
}

func (d *Database) SetNoteTrash(noteID string, isTrash bool) error {
	if !isTrash {
		note, err := d.GetNote(noteID)
		if err != nil {
			return err
		}
		if note == nil || note.NotebookID == "" {
			return fmt.Errorf("invalidNotebook")
		}
		nb, err := d.GetNotebook(note.NotebookID)
		if err != nil {
			return err
		}
		if nb == nil || nb.LocalIsDelete || nb.UserID != note.UserID {
			return fmt.Errorf("invalidNotebook")
		}
	}
	val := 0
	if isTrash {
		val = 1
	}
	_, err := d.db.Exec(`
		UPDATE notes SET is_trash = ?, is_dirty = 1, local_edited_time = ?
		WHERE note_id = ?
	`, val, time.Now().Unix(), noteID)
	return err
}

func (d *Database) MoveNote(noteID, notebookID string) error {
	_, err := d.db.Exec(`
		UPDATE notes SET notebook_id = ?, is_dirty = 1, is_trash = 0, local_is_delete = 0, local_edited_time = ?
		WHERE note_id = ?
	`, notebookID, time.Now().Unix(), noteID)
	return err
}

func (d *Database) StarNote(noteID string) error {
	_, err := d.db.Exec(`
		UPDATE notes SET is_star = CASE WHEN is_star = 1 THEN 0 ELSE 1 END, is_dirty = 1, local_edited_time = ?
		WHERE note_id = ?
	`, time.Now().Unix(), noteID)
	return err
}

func (d *Database) SetStar(noteID string, starred bool) error {
	value := 0
	if starred {
		value = 1
	}
	_, err := d.db.Exec(`UPDATE notes SET is_star = ?, is_dirty = 1, local_edited_time = ? WHERE note_id = ?`, value, time.Now().Unix(), noteID)
	return err
}

func (d *Database) HasNotes(notebookID string) (bool, error) {
	row := d.db.QueryRow(`
		SELECT COUNT(*) FROM notes 
		WHERE notebook_id = ? AND is_trash = 0 AND (local_is_delete = 0 OR local_is_delete IS NULL)
	`, notebookID)
	var count int
	err := row.Scan(&count)
	return count > 0, err
}

func (d *Database) CountNotes(notebookID string) (int, error) {
	row := d.db.QueryRow(`
		SELECT COUNT(*) FROM notes 
		WHERE notebook_id = ? AND is_trash = 0 AND (local_is_delete = 0 OR local_is_delete IS NULL)
	`, notebookID)
	var count int
	err := row.Scan(&count)
	return count, err
}

func (d *Database) CountVisibleNotes(userID string) (int, error) {
	row := d.db.QueryRow(`SELECT COUNT(*) FROM notes WHERE user_id = ? AND is_trash = 0 AND (local_is_delete = 0 OR local_is_delete IS NULL)`, userID)
	var count int
	err := row.Scan(&count)
	return count, err
}

func (d *Database) CountStarredNotes(userID string) (int, error) {
	row := d.db.QueryRow(`
		SELECT COUNT(*) FROM notes
		WHERE user_id = ? AND is_star = 1 AND is_trash = 0
		  AND (local_is_delete = 0 OR local_is_delete IS NULL)
	`, userID)
	var count int
	err := row.Scan(&count)
	return count, err
}

func (d *Database) UpdateNoteContent(noteID, content string) error {
	_, err := d.db.Exec(`
		UPDATE notes SET content = ?, init_sync = 0, content_is_dirty = 0, err = ''
		WHERE note_id = ?
	`, content, noteID)
	return err
}

func (d *Database) UpdateNoteUsn(noteID string, usn int64) error {
	_, err := d.db.Exec(`UPDATE notes SET usn = ?, is_dirty = 1 WHERE note_id = ?`, usn, noteID)
	return err
}

func (d *Database) SetNoteNotDirty(noteID string) error {
	_, err := d.db.Exec(`UPDATE notes SET is_dirty = 0 WHERE note_id = ?`, noteID)
	return err
}

func (d *Database) SetNoteError(noteID, errMsg string) error {
	_, err := d.db.Exec(`UPDATE notes SET err = ? WHERE note_id = ?`, errMsg, noteID)
	return err
}

func (d *Database) UpdateNoteAfterSync(note *models.Note, isAdd bool) error {
	tagsJSON, _ := json.Marshal(note.Tags)

	_, err := d.db.Exec(`
		UPDATE notes SET
			server_note_id = ?, usn = ?, title = ?, tags = ?, is_star = ?,
			is_dirty = 0, local_is_new = 0, local_is_delete = 0, content_is_dirty = 0, init_sync = 0, err = '',
			updated_time = COALESCE(?, updated_time), block_external_media=block_external_media OR ?
		WHERE note_id = ?
	`, note.ServerNoteID, note.Usn, note.Title, string(tagsJSON), note.IsStar, noteTime(note.UpdatedTime), note.BlockExternalMedia, note.NoteID)
	return err
}

func (d *Database) scanNote(row *sql.Row) (*models.Note, error) {
	var note models.Note
	var tagsJSON string
	var notebookID sql.NullString
	var createdTime, updatedTime, conflictTime, localEditedTime sql.NullInt64

	err := row.Scan(
		&note.ID, &note.NoteID, &note.ServerNoteID, &notebookID, &note.UserID,
		&note.Title, &note.Content, &note.Desc, &note.Abstract, &note.ImgSrc, &tagsJSON,
		&note.IsMarkdown, &note.IsTrash, &note.IsBlog, &note.IsStar, &note.Usn,
		&note.IsDirty, &note.ContentIsDirty, &note.LocalIsNew, &note.LocalIsDelete, &note.InitSync,
		&note.ConflictNoteID, &conflictTime, &note.ConflictFixed, &note.Err,
		&createdTime, &updatedTime, &localEditedTime, &note.BlockExternalMedia,
	)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}

	note.NotebookID = notebookID.String
	if tagsJSON != "" {
		json.Unmarshal([]byte(tagsJSON), &note.Tags)
	}
	if createdTime.Valid {
		t := utils.UnixToTime(createdTime.Int64)
		note.CreatedTime = &t
	}
	if localEditedTime.Valid {
		t := utils.UnixToTime(localEditedTime.Int64)
		note.LocalEditedTime = &t
	}
	if updatedTime.Valid {
		t := utils.UnixToTime(updatedTime.Int64)
		note.UpdatedTime = &t
	}
	if conflictTime.Valid {
		t := utils.UnixToTime(conflictTime.Int64)
		note.ConflictTime = &t
	}

	return &note, nil
}

func (d *Database) scanNotes(rows *sql.Rows) ([]*models.Note, error) {
	var notes []*models.Note
	for rows.Next() {
		var note models.Note
		var tagsJSON string
		var notebookID sql.NullString
		var createdTime, updatedTime, conflictTime, localEditedTime sql.NullInt64

		err := rows.Scan(
			&note.ID, &note.NoteID, &note.ServerNoteID, &notebookID, &note.UserID,
			&note.Title, &note.Content, &note.Desc, &note.Abstract, &note.ImgSrc, &tagsJSON,
			&note.IsMarkdown, &note.IsTrash, &note.IsBlog, &note.IsStar, &note.Usn,
			&note.IsDirty, &note.ContentIsDirty, &note.LocalIsNew, &note.LocalIsDelete, &note.InitSync,
			&note.ConflictNoteID, &conflictTime, &note.ConflictFixed, &note.Err,
			&createdTime, &updatedTime, &localEditedTime, &note.BlockExternalMedia,
		)
		if err != nil {
			return nil, err
		}

		note.NotebookID = notebookID.String
		if tagsJSON != "" {
			json.Unmarshal([]byte(tagsJSON), &note.Tags)
		}
		if createdTime.Valid {
			t := utils.UnixToTime(createdTime.Int64)
			note.CreatedTime = &t
		}
		if localEditedTime.Valid {
			t := utils.UnixToTime(localEditedTime.Int64)
			note.LocalEditedTime = &t
		}
		if updatedTime.Valid {
			t := utils.UnixToTime(updatedTime.Int64)
			note.UpdatedTime = &t
		}
		if conflictTime.Valid {
			t := utils.UnixToTime(conflictTime.Int64)
			note.ConflictTime = &t
		}

		notes = append(notes, &note)
	}
	return notes, nil
}

func (d *Database) CopyNoteForConflict(noteID string) (*models.Note, error) {
	original, err := d.GetNote(noteID)
	if err != nil || original == nil {
		return nil, err
	}

	newNote := &models.Note{
		ID:                 utils.ObjectId(),
		NoteID:             utils.ObjectId(),
		NotebookID:         original.NotebookID,
		UserID:             original.UserID,
		Title:              original.Title,
		Content:            original.Content,
		BlockExternalMedia: original.BlockExternalMedia,
		Tags:               original.Tags,
		IsMarkdown:         original.IsMarkdown,
		IsDirty:            true,
		LocalIsNew:         true,
		ConflictNoteID:     noteID,
		// The current UI does not provide the legacy interactive conflict
		// resolver. Keep the local edit as an ordinary new note and allow the
		// second push pass to upload it automatically instead of leaving the
		// client permanently dirty.
		ConflictFixed:   true,
		InitSync:        false,
		CreatedTime:     original.CreatedTime,
		UpdatedTime:     original.UpdatedTime,
		LocalEditedTime: original.LocalEditedTime,
	}

	t := time.Now()
	newNote.ConflictTime = &t

	err = d.InsertNote(newNote)
	if err != nil {
		return nil, err
	}

	return newNote, nil
}

func (d *Database) CountNotesByTag(userID, tagName string) (int, error) {
	rows, err := d.db.Query(`
		SELECT COUNT(*) FROM notes 
		WHERE user_id = ? AND is_trash = 0 AND tags LIKE ?
	`, userID, "%\""+tagName+"\"%")
	if err != nil {
		return 0, err
	}
	defer rows.Close()

	var count int
	if rows.Next() {
		rows.Scan(&count)
	}
	return count, nil
}

func (d *Database) GetNoteFiles(noteID string) ([]*models.FileRef, error) {
	var files []*models.FileRef

	attachs, err := d.GetAttachsByNote(noteID)
	if err == nil {
		for _, att := range attachs {
			files = append(files, &models.FileRef{
				FileID:       att.FileID,
				ServerFileID: att.ServerFileID,
				Type:         att.Type,
				Title:        att.Title,
				Path:         att.Path,
				IsAttach:     true,
				HasBody:      true,
				IsDirty:      att.IsDirty,
			})
		}
	}

	return files, nil
}

func notebookValue(id string, trash bool) any {
	if id == "" && trash {
		return nil
	}
	return id
}
