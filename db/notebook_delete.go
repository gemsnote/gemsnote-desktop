package db

import (
	"fmt"
	"github.com/gemsnote/gemsnote/models"
	"time"
)

func (d *Database) DeleteNotebookWithNotes(userID, notebookID string, deleteNotes bool) error {
	tx, err := d.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var children int
	if err = tx.QueryRow(`SELECT COUNT(*) FROM notebooks WHERE user_id = ? AND parent_notebook_id = ? AND local_is_delete = 0`, userID, notebookID).Scan(&children); err != nil {
		return err
	}
	if children > 0 && !deleteNotes {
		return fmt.Errorf("笔记本下有子笔记本")
	}
	ids := []string{notebookID}
	if deleteNotes {
		rows, e := tx.Query(`WITH RECURSIVE tree(id) AS (SELECT notebook_id FROM notebooks WHERE user_id=? AND notebook_id=? UNION SELECT b.notebook_id FROM notebooks b JOIN tree t ON b.parent_notebook_id=t.id WHERE b.user_id=? AND local_is_delete=0) SELECT id FROM tree`, userID, notebookID, userID)
		if e != nil {
			return e
		}
		ids = nil
		for rows.Next() {
			var id string
			if e = rows.Scan(&id); e != nil {
				rows.Close()
				return e
			}
			ids = append(ids, id)
		}
		e = rows.Err()
		rows.Close()
		if e != nil {
			return e
		}
	}
	for _, notebookID = range ids {
		var notes int
		if err = tx.QueryRow(`SELECT COUNT(*) FROM notes WHERE user_id = ? AND notebook_id = ? AND is_trash = 0 AND local_is_delete = 0`, userID, notebookID).Scan(&notes); err != nil {
			return err
		}
		if notes > 0 && !deleteNotes {
			return fmt.Errorf("notebookHasNotes")
		}
		if deleteNotes {
			if _, err = tx.Exec(`UPDATE notes SET is_trash = 1, local_is_delete = 0 WHERE user_id = ? AND notebook_id = ? AND is_trash = 0 AND local_is_delete = 0`, userID, notebookID); err != nil {
				return err
			}
			if _, err = tx.Exec(`INSERT OR IGNORE INTO notebook_delete_options (notebook_id) VALUES (?)`, notebookID); err != nil {
				return err
			}
		}
		if _, err = tx.Exec(`UPDATE notebooks SET is_trash=1, is_dirty = 1, local_is_delete = 1, updated_time = ? WHERE user_id = ? AND notebook_id = ?`, time.Now().Unix(), userID, notebookID); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (d *Database) NotebookDeleteNotes(notebookID string) bool {
	var count int
	_ = d.db.QueryRow(`SELECT COUNT(*) FROM notebook_delete_options WHERE notebook_id = ?`, notebookID).Scan(&count)
	return count > 0
}

func (d *Database) GetTrashNotebooks(user string) ([]*models.Notebook, error) {
	rows, err := d.db.Query(`SELECT _id,notebook_id,server_notebook_id,user_id,parent_notebook_id,title,seq,(SELECT count(*) FROM notes n WHERE n.notebook_id=b.notebook_id AND n.is_trash=1 AND COALESCE(n.local_is_delete,0)=0),url_title,is_blog,is_trash,usn,is_dirty,local_is_new,local_is_delete,created_time,updated_time FROM notebooks b WHERE user_id=? AND is_trash=1 ORDER BY seq,title`, user)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return d.scanNotebooks(rows)
}
func (d *Database) AcknowledgeNotebookTrash(user, id string) error {
	_, err := d.db.Exec(`WITH RECURSIVE tree(id) AS (SELECT notebook_id FROM notebooks WHERE user_id=? AND notebook_id=? UNION SELECT b.notebook_id FROM notebooks b JOIN tree t ON b.parent_notebook_id=t.id WHERE b.user_id=?) UPDATE notebooks SET is_trash=1,local_is_delete=0,is_dirty=0 WHERE user_id=? AND notebook_id IN(SELECT id FROM tree)`, user, id, user, user)
	return err
}
