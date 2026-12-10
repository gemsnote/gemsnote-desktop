package db

// EvictTrashPayloads never touches dirty rows: local work must first reach the
// server. It returns only paths belonging to evicted, unshared cache entries.
func (d *Database) EvictTrashPayloads(user string) ([]string, error) {
	tx, err := d.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	paths := []string{}
	rows, err := tx.Query(`SELECT COALESCE(path,'') FROM attachs WHERE note_id IN(SELECT note_id FROM notes WHERE user_id=? AND is_trash=1 AND is_dirty=0 AND content_is_dirty=0)`, user)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var p string
		if err = rows.Scan(&p); err != nil {
			rows.Close()
			return nil, err
		}
		paths = append(paths, p)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	ref := `((i.file_id<>'' AND instr(n.content,i.file_id)>0) OR (COALESCE(i.server_file_id,'')<>'' AND instr(n.content,i.server_file_id)>0))`
	rows, err = tx.Query(`SELECT i.file_id,COALESCE(i.path,'') FROM images i WHERE i.user_id=? AND i.is_dirty=0 AND EXISTS(SELECT 1 FROM notes n WHERE n.user_id=i.user_id AND n.is_trash=1 AND n.is_dirty=0 AND n.content_is_dirty=0 AND `+ref+`) AND NOT EXISTS(SELECT 1 FROM notes n WHERE n.user_id=i.user_id AND (n.is_trash=0 OR n.is_dirty=1 OR n.content_is_dirty=1) AND `+ref+`) AND NOT EXISTS(SELECT 1 FROM note_histories h JOIN notes n ON n.note_id=h.note_id WHERE n.user_id=i.user_id AND (n.is_trash=0 OR n.is_dirty=1 OR n.content_is_dirty=1) AND ((i.file_id<>'' AND instr(h.content,i.file_id)>0) OR (COALESCE(i.server_file_id,'')<>'' AND instr(h.content,i.server_file_id)>0)))`, user)
	if err != nil {
		return nil, err
	}
	imageIDs := []string{}
	for rows.Next() {
		var id, path string
		if err = rows.Scan(&id, &path); err != nil {
			rows.Close()
			return nil, err
		}
		imageIDs = append(imageIDs, id)
		paths = append(paths, path)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	for _, table := range []string{"attachs", "note_histories"} {
		if _, err = tx.Exec(`DELETE FROM `+table+` WHERE note_id IN(SELECT note_id FROM notes WHERE user_id=? AND is_trash=1 AND is_dirty=0 AND content_is_dirty=0)`, user); err != nil {
			return nil, err
		}
	}
	for _, id := range imageIDs {
		if _, err = tx.Exec(`DELETE FROM images WHERE user_id=? AND file_id=? AND is_dirty=0`, user, id); err != nil {
			return nil, err
		}
	}
	if _, err = tx.Exec(`UPDATE notes SET content='',desc='',abstract='',img_src='',tags='[]',init_sync=0 WHERE user_id=? AND is_trash=1 AND is_dirty=0 AND content_is_dirty=0`, user); err != nil {
		return nil, err
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	return paths, nil
}

func (d *Database) CachedPathReferenced(path string) (bool, error) {
	var present bool
	err := d.db.QueryRow(`SELECT EXISTS(SELECT 1 FROM images WHERE path=? UNION ALL SELECT 1 FROM attachs WHERE path=?)`, path, path).Scan(&present)
	return present, err
}
