package db

// Privacy flags use server IDs so local ID remapping cannot turn a private
// object into a public one. The account ID keeps equal remote IDs isolated.
func (d *Database) SetPrivacy(userID, kind, remoteID string, private bool) error {
	if userID == "" || remoteID == "" || kind != "note" && kind != "notebook" {
		return nil
	}
	_, err := d.db.Exec(`INSERT INTO privacy_flags(user_id,kind,remote_id,is_private)
		VALUES(?,?,?,?) ON CONFLICT(user_id,kind,remote_id) DO UPDATE SET is_private=excluded.is_private`,
		userID, kind, remoteID, private)
	return err
}

func (d *Database) Privacy(userID, kind, remoteID string) bool {
	var private bool
	if userID == "" || remoteID == "" {
		return false
	}
	_ = d.db.QueryRow(`SELECT is_private FROM privacy_flags WHERE user_id=? AND kind=? AND remote_id=?`, userID, kind, remoteID).Scan(&private)
	return private
}

func (d *Database) UpdatePrivacyUSN(userID, kind, localID string, usn int64) error {
	if usn <= 0 || userID == "" || localID == "" {
		return nil
	}
	if kind == "note" {
		_, err := d.db.Exec(`UPDATE notes SET usn=? WHERE user_id=? AND note_id=?`, usn, userID, localID)
		return err
	}
	if kind == "notebook" {
		_, err := d.db.Exec(`UPDATE notebooks SET usn=? WHERE user_id=? AND notebook_id=?`, usn, userID, localID)
		return err
	}
	return nil
}
